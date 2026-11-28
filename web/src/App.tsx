import React from "react";
import { BrowserRouter, Route, Routes, Navigate } from "react-router-dom";
import { SplitEditor } from "src/SplitSingle";
import { SplitShare } from "~/pages/SplitShare";

export const App = () => {
  return (
    <BrowserRouter>
      <Routes>
        {/* One parent route, so the editor stays mounted when a new split's
            URL changes from / to /splits/:id after its first save. */}
        <Route element={<SplitEditor />}>
          <Route path="/" element={null} />
          <Route path="/splits" element={null} />
          <Route path="/splits/:id" element={null} />
        </Route>

        <Route path="/splits/:id/view" element={<SplitShare />} />

        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </BrowserRouter>
  );
};
