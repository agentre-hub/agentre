export interface LocalPageEntry {
  port: number;
  command: string;
}

export type LocalPageFailureKind =
  | "offline"
  | "not_same_site"
  | "port_forward_disabled"
  | "frame_blocked"
  | "certificate"
  | "forward_failed"
  | "unreachable"
  | "error";

export type LocalPageForwardFailureKind =
  | "tls-verification"
  | "no-listener"
  | "name-resolution"
  | "device-unreachable"
  | (string & {});

export type LocalPageResolveResult =
  | {
      ok: true;
      /** Embeddable http(s) URL to load in the iframe. */
      url: string;
      /** True when served via port forwarding. */
      forwarded?: boolean;
      /** Optional URL for opening externally (defaults to `url`). */
      openUrl?: string;
    }
  | {
      ok: false;
      kind: LocalPageFailureKind;
      /** Optional URL that can still be opened externally / in a new tab. */
      openUrl?: string;
      /** True when failure originated on a port-forwarded remote connection. */
      forwarded?: boolean;
      /** Structured forward-layer failure token (e.g. "tls-verification", "no-listener"). */
      forwardFailure?: LocalPageForwardFailureKind;
      /**
       * Optional structured preflight detail (e.g. "X-Frame-Options: DENY").
       * Raw unknown machine/transport error messages must not be placed here.
       */
      detail?: string;
    };

export interface LocalPagesPort {
  /** List listening pages from the session's running processes. */
  list(): Promise<readonly LocalPageEntry[]>;
  /**
   * Resolve a target URL into an embeddable URL.
   * Preflight probing (frame headers / TLS) is optional; hosts without it
   * return `{ ok: true, url }` directly or a typed failure kind.
   */
  resolve(url: string): Promise<LocalPageResolveResult>;
}
