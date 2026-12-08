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

package query

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"log/slog"
	"sync"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
)

const (
	// refusalsToSwitch is how many heartbeats in a row the core refuses, with
	// the module off or the credential unknown, before observability is off.
	refusalsToSwitch = 2
	// disabledKid is the disabled key set's one key.
	disabledKid = "observability-disabled"
	// turnedOff is why observability is off when an admin turned it off.
	turnedOff = "turned_off"
	// sinceBefore is why observability is off when the keys file says so at start.
	sinceBefore = "off_before_restart"
)

// refusal is a heartbeat the core answered 401, with the error code it gave.
type refusal struct{ code string }

func (*refusal) Error() string { return "the core refused the heartbeat with 401" }

// offCode is the code of a refusal that says the module is off or the
// credential is unknown, or "" for any other outcome.
func offCode(err error) string {
	var r *refusal
	if errors.As(err, &r) && (r.code == obsproto.ModuleInactive || r.code == obsproto.CredentialRefused) {
		return r.code
	}
	return ""
}

// Switch is whether observability is on. Only amp-api's answers turn it, so it
// stays as it is while amp-api is down. While it is off amp-observer refuses
// reads, and the keys file holds the disabled key set, so the collector
// refuses spans. A nil Switch is always on.
type Switch struct {
	log *slog.Logger
	// turned wakes the keys file's loop.
	turned chan struct{}

	mu       sync.Mutex
	why      string // why it is off, or ""
	refusals int
}

// NewSwitch is a Switch that is on.
func NewSwitch(log *slog.Logger) *Switch {
	return &Switch{log: log, turned: make(chan struct{}, 1)}
}

// Off reports whether observability is off.
func (s *Switch) Off() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.why != ""
}

// heard counts a heartbeat's outcome; enough refusals in a row turn it off.
func (s *Switch) heard(err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code := offCode(err)
	if code == "" {
		s.refusals = 0
		return
	}
	s.refusals++
	if s.refusals >= refusalsToSwitch {
		s.turn(code)
	}
}

// told turns it as the core's answer to a report says: off when an admin
// turned it off, and on otherwise, since the module is on.
func (s *Switch) told(off bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if off {
		s.turn(turnedOff)
		return
	}
	s.turn("")
}

// wasOff turns it off, as it was before a restart.
func (s *Switch) wasOff() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turn(sinceBefore)
}

// turn turns it off for why, or on when why is "", logging each change. The
// caller holds mu.
func (s *Switch) turn(why string) {
	if why == s.why {
		return
	}
	s.why = why
	const refusing = "; refusing every span and read until "
	switch why {
	case "":
		s.log.Info("amp-observer: observability is on")
	case turnedOff:
		s.log.Info("amp-observer: an admin turned observability off" + refusing + "it is on")
	case obsproto.CredentialRefused:
		s.log.Warn("amp-observer: amp-api doesn't know amp-observer's credential"+refusing+"it does", "code", why)
	case obsproto.ModuleInactive:
		s.log.Warn("amp-observer: amp-api says the observability module is off"+refusing+"it is on", "code", why)
	default:
		s.log.Warn("amp-observer: observability was off before the restart" + refusing + "amp-api says it is on")
	}
	select {
	case s.turned <- struct{}{}:
	default:
	}
}

// wake is signalled when the switch is turned; nil for a nil Switch.
func (s *Switch) wake() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.turned
}

// newDisabledKeys is a key set of one new public key whose private key is
// dropped at once, so it verifies no token.
func newDisabledKeys() (map[string]*rsa.PublicKey, error) {
	k, err := rsa.GenerateKey(rand.Reader, minKeyBits)
	if err != nil {
		return nil, err
	}
	return map[string]*rsa.PublicKey{disabledKid: &k.PublicKey}, nil
}
