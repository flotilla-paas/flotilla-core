import { Suspense } from "react";
import { ConsoleApp } from "@/components/ConsoleApp";

export default function Page() {
  return (
    <Suspense fallback={<main className="p-8 text-slate-400">Loading Console…</main>}>
      <ConsoleApp />
    </Suspense>
  );
}
