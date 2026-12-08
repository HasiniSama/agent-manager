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

import React from "react";
import { Navigate, Route, Routes } from "react-router-dom";
import { EditObservability } from "./subComponents/EditObservability";
import { ObservabilityView } from "./subComponents/ObservabilityView";
import { SetUpObservability } from "./subComponents/SetUpObservability";
import { useObservabilityPaths } from "./subComponents/useObservabilityPaths";

/** The Observability pages: how it is set up, setting it up, and changing it. */
export const ObservabilityOrganization: React.FC = () => {
  const { view } = useObservabilityPaths();
  return (
    <Routes>
      <Route index element={<ObservabilityView />} />
      <Route path="setup" element={<SetUpObservability />} />
      <Route path="reconfigure" element={<SetUpObservability key="reconfigure" reconfigure />} />
      <Route path="edit" element={<EditObservability />} />
      <Route path="*" element={<Navigate to={view} replace />} />
    </Routes>
  );
};

export default ObservabilityOrganization;
