// Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
//
// Choreo Labs LLC licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package observability

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/dbx"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/initfiles"
)

const (
	// observerSubject starts the subject of each credential the module makes.
	observerSubject = "amp-observer:"
	// setupSubject is the subject of the setup token.
	setupSubject = "amp-observer-setup"
	// setupTokenTTL is how long a setup token is good for, and
	// setupTokenEvery how often a new one is written.
	setupTokenTTL   = 10 * time.Minute
	setupTokenEvery = 3 * time.Minute
	// setupTokenRetry is how soon to try again when it can't be written.
	setupTokenRetry = 5 * time.Second
)

// observerCredential is a credential the module made for amp-observer.
type observerCredential struct {
	ID        string    `gorm:"column:id;primaryKey"`
	Subject   string    `gorm:"column:subject"`
	SelfMade  bool      `gorm:"column:self_made"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

func (observerCredential) TableName() string { return "mod_observability_credentials" }

// issuer is what makes credentials and tokens: the module's Runtime.
type issuer interface {
	IssueCredential(ctx context.Context, req modkit.CredentialRequest) (modkit.Credential, error)
	RevokeCredential(ctx context.Context, id string) error
	IssueToken(ctx context.Context, req modkit.TokenRequest) (string, error)
}

// credentials makes amp-observer's credentials.
type credentials struct {
	db     func() *gorm.DB
	log    *slog.Logger
	issuer issuer
}

// issue makes a new credential and revokes those it replaces: every other
// one, or with selfMade only those amp-observer asked for itself, so that one
// an admin was shown keeps working.
func (c credentials) issue(ctx context.Context, selfMade bool) (string, error) {
	db := c.db().WithContext(ctx)
	var old []observerCredential
	q := db.Model(&observerCredential{})
	if selfMade {
		q = q.Where("self_made = ?", true)
	}
	if err := q.Find(&old).Error; err != nil {
		return "", err
	}
	row := observerCredential{Subject: observerSubject + uuid.NewString(), SelfMade: selfMade, CreatedAt: dbx.Now()}
	cred, err := c.issuer.IssueCredential(ctx, modkit.CredentialRequest{Workload: QueryWorkload, Subject: row.Subject})
	if err != nil {
		return "", err
	}
	row.ID = cred.ID
	if err := db.Create(&row).Error; err != nil {
		return "", errors.Join(err, c.issuer.RevokeCredential(ctx, cred.ID))
	}
	for _, o := range old {
		if err := c.issuer.RevokeCredential(ctx, o.ID); err != nil && !errors.Is(err, modkit.ErrNotFound) {
			return "", err
		}
		if err := db.Delete(&o).Error; err != nil {
			return "", err
		}
	}
	return cred.Secret, nil
}

// replacedAt is when an admin last made a credential, which replaced every
// other, or the zero time.
func (c credentials) replacedAt(ctx context.Context) (time.Time, error) {
	var last []observerCredential
	err := c.db().WithContext(ctx).Where("self_made = ?", false).Order("created_at DESC").Limit(1).Find(&last).Error
	if len(last) == 0 {
		return time.Time{}, err
	}
	return last[0].CreatedAt, err
}

// observerOnly lets in only amp-observer's heartbeat tokens, and none from a
// credential the module has replaced. A token minted with IssueToken names no
// workload.
func (c credentials) observerOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		wl, ok := modkit.WorkloadFrom(r.Context())
		if !ok || wl.Name != QueryWorkload {
			writeError(w, http.StatusForbidden, "only amp-observer may call this")
			return
		}
		if strings.HasPrefix(wl.Subject, observerSubject) {
			var n int64
			if err := c.db().WithContext(r.Context()).Model(&observerCredential{}).Where("subject = ?", wl.Subject).Count(&n).Error; err != nil {
				c.log.ErrorContext(r.Context(), "observability: reading amp-observer's credentials failed", "error", err)
				writeError(w, http.StatusInternalServerError, "reading amp-observer's credentials failed")
				return
			}
			if n == 0 {
				writeError(w, http.StatusUnauthorized, "amp-observer's credential was replaced")
				return
			}
		}
		h(w, r)
	}
}

// selfIssue serves POST /internal/credential: a credential for the
// amp-observer on Agent Manager's machine, which holds the setup token.
func (c credentials) selfIssue(w http.ResponseWriter, r *http.Request) {
	wl, ok := modkit.WorkloadFrom(r.Context())
	if !ok || wl.Name != "" || wl.Subject != setupSubject {
		writeError(w, http.StatusForbidden, "only the setup token gets a credential")
		return
	}
	secret, err := c.issue(r.Context(), true)
	if err != nil {
		c.fail(w, r, err)
		return
	}
	writeSecret(w, http.StatusCreated, obsproto.CredentialResponse{Credential: secret})
}

// fail answers a credential that could not be made with 500.
func (c credentials) fail(w http.ResponseWriter, r *http.Request, err error) {
	c.log.ErrorContext(r.Context(), "observability: making amp-observer's credential failed", "error", err)
	writeError(w, http.StatusInternalServerError, "making amp-observer's credential failed")
}

// writeSecret writes v, which holds a secret, so that nothing keeps it.
func writeSecret(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, v)
}

// keepSetupToken keeps a short-lived setup token in the file at path, which
// only the amp-observer on this machine reads, until ctx ends. The folder is
// this user's only once observability runs here, so it waits for that.
func (c credentials) keepSetupToken(ctx context.Context, path string) error {
	for {
		wait := setupTokenEvery
		if err := c.writeSetupToken(ctx, path); err != nil {
			wait = setupTokenRetry
			if !errors.Is(err, fs.ErrPermission) && ctx.Err() == nil {
				c.log.WarnContext(ctx, "observability: writing the setup token failed", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// writeSetupToken writes a new setup token to the file at path, if it can be
// written.
func (c credentials) writeSetupToken(ctx context.Context, path string) error {
	if err := writable(path); err != nil {
		return err
	}
	token, err := c.issuer.IssueToken(ctx, modkit.TokenRequest{
		Subject: setupSubject, Scopes: []string{obsproto.ScopeCredentialIssue}, TTL: setupTokenTTL,
	})
	if err != nil {
		return err
	}
	return initfiles.WriteFile(path, []byte(token), 0o600, nil)
}

// writable reports why no file can be written in path's folder, or nil.
func writable(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".check-")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}
