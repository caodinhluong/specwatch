import type { Metadata } from 'next';
import './globals.css';

export const metadata: Metadata = {
  title: 'SpecWatch — Distributed Playwright & Visual Regression Runner',
  description:
    'Go Control Plane + NATS JetStream + MinIO S3 + Playwright data-driven E2E and pixel-level visual diffing.',
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body className="antialiased">{children}</body>
    </html>
  );
}
