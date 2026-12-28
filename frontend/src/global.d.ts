// Ambient types for the window.ravenrec host bridge the shell exposes to the renderer.
// Imports the renderer-safe contract only, so no host-side
// code is pulled into the renderer program.
import type { RavenrecBridge } from './api/bridge-contract';

declare global {
  interface Window {
    readonly ravenrec?: RavenrecBridge;
  }

  // Inlined by Vite at build time from frontend/package.json (see vite.config.ts `define`).
  const __APP_VERSION__: string;
}

export {};
