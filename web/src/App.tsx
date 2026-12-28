import { Navigate, Route, Routes } from "react-router-dom";
import { AuthProvider } from "./auth";
import { ToastProvider } from "./toast";
import { GuestOnly, HomeRedirect, Layout, RequireAuth } from "./components/Layout";
import Login from "./pages/Login";
import Register from "./pages/Register";
import Months from "./pages/Months";
import MonthDetails from "./pages/MonthDetails";
import Account from "./pages/Account";

/** SPA routes mirroring the Flask URL map (fallback -> /login). */
export default function App() {
  return (
    <ToastProvider>
      <AuthProvider>
        <Routes>
          <Route element={<Layout />}>
            <Route path="/" element={<HomeRedirect />} />
            <Route element={<GuestOnly />}>
              <Route path="/login" element={<Login />} />
              <Route path="/register" element={<Register />} />
            </Route>
            <Route element={<RequireAuth />}>
              <Route path="/months" element={<Months />} />
              <Route path="/months/:id" element={<MonthDetails />} />
              <Route path="/account" element={<Account />} />
            </Route>
            <Route path="*" element={<Navigate to="/login" replace />} />
          </Route>
        </Routes>
      </AuthProvider>
    </ToastProvider>
  );
}
