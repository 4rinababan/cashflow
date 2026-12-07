import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider, createBrowserRouter } from "react-router";
import { ApiError } from "./api/http";
import { SessionProvider } from "./session/session";
import { Splash } from "./components/Splash";
import Landing from "./pages/Landing";
import Login from "./pages/Login";
import Register from "./pages/Register";
import NotFound from "./pages/NotFound";
import "./index.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      // Retrying a 4xx never changes the answer.
      retry: (count, err) => !(err instanceof ApiError && err.status < 500) && count < 2,
      refetchOnWindowFocus: true,
    },
  },
});

// The signed-in app loads on demand, so the landing page stays small.
const router = createBrowserRouter([
  { path: "/", element: <Landing /> },
  { path: "/masuk", element: <Login /> },
  { path: "/daftar", element: <Register /> },
  { path: "/lupa-password", lazy: async () => ({ Component: (await import("./pages/ForgotPassword")).default }) },
  {
    path: "/app",
    lazy: async () => ({ Component: (await import("./pages/app/AppLayout")).default }),
    children: [
      { index: true, lazy: async () => ({ Component: (await import("./pages/app/Dashboard")).default }) },
      { path: "transaksi", lazy: async () => ({ Component: (await import("./pages/app/Transactions")).default }) },
      { path: "scan", lazy: async () => ({ Component: (await import("./pages/app/Scan")).default }) },
      { path: "laporan", lazy: async () => ({ Component: (await import("./pages/app/Reports")).default }) },
      { path: "akun", lazy: async () => ({ Component: (await import("./pages/app/Accounts")).default }) },
      { path: "kategori", lazy: async () => ({ Component: (await import("./pages/app/Categories")).default }) },
      { path: "workspace", lazy: async () => ({ Component: (await import("./pages/app/Workspaces")).default }) },
      { path: "notifikasi", lazy: async () => ({ Component: (await import("./pages/app/Notifications")).default }) },
      { path: "profil", lazy: async () => ({ Component: (await import("./pages/app/Profile")).default }) },
    ],
  },
  { path: "*", element: <NotFound /> },
]);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <SessionProvider>
        <Splash>
          <RouterProvider router={router} />
        </Splash>
      </SessionProvider>
    </QueryClientProvider>
  </StrictMode>,
);
