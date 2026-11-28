import type { Metadata } from "next";
import "./globals.css";
export const metadata: Metadata = {
  title: "Continuum",
  description: "Personal memory and open loops.",
};
export default function Layout({children}: {children:React.ReactNode}) {
  return <html lang="en"><body>{children}</body></html>;
}
