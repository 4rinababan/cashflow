import { Link } from "react-router";

export default function NotFound() {
  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-4 px-5 text-center">
      <p className="text-6xl font-extrabold text-brand">404</p>
      <p className="text-slate-600">Halaman tidak ditemukan.</p>
      <Link to="/" className="font-semibold text-brand hover:underline">
        Kembali ke beranda
      </Link>
    </div>
  );
}
