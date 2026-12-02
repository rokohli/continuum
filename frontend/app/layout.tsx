import type { Metadata } from "next";
import localFont from "next/font/local";
import "./globals.css";

const figtree = localFont({src:"./fonts/Figtree.ttf",weight:"400 900",display:"swap"});
export const metadata: Metadata = {
  title: "Continuum",
  description: "Personal memory, commitments, and approved actions.",
};
export default function Layout({children}: {children:React.ReactNode}) {
  return <html lang="en"><body className={figtree.className}>{children}</body></html>;
}
