import { Suspense } from "react";
import { ConsoleApp } from "@/components/ConsoleApp";

export default function Page() {
  return (
    <Suspense fallback={<main className="grid min-h-dvh place-items-center p-6 text-sm text-muted">Loading Console…</main>}>
      <ConsoleApp />
    </Suspense>
  );
}
