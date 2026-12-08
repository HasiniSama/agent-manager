/**
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

import { useState } from "react";
import { Box, Button, Typography } from "@wso2/oxygen-ui";
import { Check, Copy } from "@wso2/oxygen-ui-icons-react";
import { copyToClipboard } from "@agent-management-platform/shared-component";

const COPY_FEEDBACK_MS = 1500;

interface CommandFieldProps {
  /** What is displayed; carries a placeholder where the credential goes. */
  display: string;
  /** What is copied; carries the real credential. Defaults to `display`. */
  copyValue?: string;
  /** What the text is: a shell command, or lines for a file. */
  kind?: string;
  copyLabel: string;
}

/** A command with a Copy button. */
export function CommandField({ display, copyValue, kind = "bash", copyLabel }: CommandFieldProps) {
  const [copied, setCopied] = useState(false);
  // The browser can't copy, as over plain http: show it all, to copy by hand.
  const [byHand, setByHand] = useState(false);

  const handleCopy = async () => {
    if (!(await copyToClipboard(copyValue ?? display))) {
      setByHand(true);
      return;
    }
    setCopied(true);
    setTimeout(() => setCopied(false), COPY_FEEDBACK_MS);
  };

  return (
    <Box sx={{ border: "1px solid", borderColor: "divider", borderRadius: 1, overflow: "hidden" }}>
      <Box
        sx={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          px: 2,
          py: 0.5,
          borderBottom: "1px solid",
          borderColor: "divider",
        }}
      >
        <Typography variant="caption" color="text.secondary" sx={{ fontFamily: "monospace" }}>
          {kind}
        </Typography>
        <Button
          size="small"
          aria-label={`Copy ${copyLabel}`}
          onClick={() => void handleCopy()}
          startIcon={copied ? <Check size={14} /> : <Copy size={14} />}
          sx={{ textTransform: "none", color: "text.secondary", minWidth: 0 }}
        >
          {copied ? "Copied" : "Copy"}
        </Button>
      </Box>
      <Box
        component="pre"
        sx={{
          m: 0,
          p: 2,
          fontFamily: "monospace",
          fontSize: "0.875rem",
          whiteSpace: "pre-wrap",
          wordBreak: "break-all",
          bgcolor: "action.hover",
        }}
      >
        {byHand ? (copyValue ?? display) : display}
      </Box>
      {byHand && (
        <Typography variant="body2" color="text.secondary" sx={{ px: 2, py: 1 }}>
          Your browser can&apos;t copy this. Select the text and copy it yourself.
        </Typography>
      )}
    </Box>
  );
}
