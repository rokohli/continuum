import type { Metadata } from "next";
import localFont from "next/font/local";
import "./globals.css";

const interTight = localFont({src:"./fonts/InterTight.ttf",weight:"100 900",display:"swap"});
const jetbrains = localFont({src:"./fonts/JetBrainsMono.ttf",weight:"100 800",display:"swap",variable:"--font-mono"});
export const metadata: Metadata = {
  title: "Continuum",
  description: "Personal memory, commitments, and approved actions.",
  other: {
    "continuum-revision": process.env.NEXT_PUBLIC_APP_REVISION ?? "dev",
  },
};
export default function Layout({children}: {children:React.ReactNode}) {
  return <html lang="en"><body className={interTight.className+" "+jetbrains.variable}>{children}</body></html>;
}
