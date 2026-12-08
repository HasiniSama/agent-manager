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

import { TextInput } from "@agent-management-platform/views";

interface PublicUrlFieldProps {
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
}

export function PublicUrlField({ value, onChange, disabled }: PublicUrlFieldProps) {
  return (
    <TextInput
      label="Public URL (optional)"
      fullWidth
      size="small"
      value={value}
      onChange={(e) => onChange(e.target.value)}
      placeholder="https://observability.example.com"
      helperText="Where agents and people reach observability. Leave it empty if they're all on the same machine as Agent Manager."
      disabled={disabled}
    />
  );
}
