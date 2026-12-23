import type { NextConfig } from "next";

const config: NextConfig = {
  output: "standalone",
  poweredByHeader: false,
  devIndicators: false,
  experimental: { proxyTimeout: 300000, proxyClientMaxBodySize: "256mb" },
  async rewrites() {
    const origin = process.env.API_INTERNAL ?? "http://127.0.0.1:8080";
    return [{ source: "/api/:path*", destination: origin + "/api/:path*" }];
  },
  async headers() {
    return [{ source: "/:path*", headers: [
      { key: "Referrer-Policy", value: "no-referrer" },
      { key: "X-Content-Type-Options", value: "nosniff" },
      { key: "X-Frame-Options", value: "DENY" },
      { key: "X-Continuum-Revision", value: process.env.NEXT_PUBLIC_APP_REVISION ?? "dev" },
    ] }];
  },
};
export default config;
