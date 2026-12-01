// Copyright The Perses Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Client of the platform (b3/AKP) APIs. The platform runs identity in one of two modes, given by
// akp.misc.v2.ServerInfoService/GetServerInfo (the same way platform-ui decides, see its utils/identity/mode.ts):
// - v1_only and dual (and a platform older than GetServerInfo): the v1 REST API and the v1 sign-in pages, as before;
// - v2_only: the v1 API is gone, the v2 Connect API (/api/v2) is used and the sign-in goes through iam (Casdoor).

const akpBasePath = '/api/v2';
const csrfCookie = '_csrf';
// iam's hosted sign-in page (Casdoor), served under the accounts path of the platform.
const iamLoginPath = '/accounts/iam/casdoor/login';

export type IdentityModeName = 'dual' | 'v2_only';

export interface IdentityInfo {
  mode: IdentityModeName;
  // Where the iam services are mounted (e.g. iam.identity.v1.SignInService).
  iamBasePath: string;
  // Casdoor's public URL; '' when the platform does not say.
  casdoorUrl: string;
}

const DUAL_FALLBACK: IdentityInfo = { mode: 'dual', iamBasePath: akpBasePath, casdoorUrl: '' };

interface ServerInfoResponse {
  identityMode?: string;
  iamBasePath?: string;
  casdoorPublicUrl?: string;
}

/**
 * URL of a platform (b3) API. Those live at the root (no Perses API prefix). In local dev on a bb.test
 * host the platform accounts server runs on :3003, mirroring getServerDomain("3003") in ui-modules.
 * b3 only allows CORS from *.bb.test origins, so open Perses at http://bb.test:<port> (not localhost).
 */
export function platformURL(path: string): string {
  const { protocol, hostname, origin } = window.location;
  if (hostname === 'bb.test' || hostname.endsWith('.bb.test')) {
    return `${protocol}//${hostname}:3003${path}`;
  }
  return origin + path;
}

function readCookie(name: string): string | undefined {
  const prefix = `${name}=`;
  const cookie = document.cookie.split('; ').find((c) => c.startsWith(prefix));
  return cookie ? decodeURIComponent(cookie.slice(prefix.length)) : undefined;
}

export class PlatformError extends Error {
  constructor(
    readonly status: number,
    message: string
  ) {
    super(message);
  }
}

/**
 * Calls a procedure of the platform's v2 Connect API, like the platform's own UIs do: a JSON POST with the
 * session cookie, the CSRF token and X-Requested-With.
 */
export async function callPlatformV2<T>(procedure: string, basePath = akpBasePath, body: object = {}): Promise<T> {
  const csrfToken = readCookie(csrfCookie);
  const response = await fetch(platformURL(`${basePath}/${procedure}`), {
    method: 'POST',
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
      'X-Requested-With': 'xmlhttprequest',
      ...(csrfToken ? { 'X-Csrf-Token': csrfToken } : {}),
    },
    body: JSON.stringify(body),
  });
  if (!response.ok) {
    throw new PlatformError(response.status, `${procedure} failed with status ${response.status}`);
  }
  return (await response.json()) as T;
}

function toIdentityInfo(res: ServerInfoResponse): IdentityInfo {
  if (res.identityMode === 'IDENTITY_MODE_V1_ONLY') {
    // A platform without iam: the v1 API, like dual.
    return DUAL_FALLBACK;
  }
  if (res.identityMode !== 'IDENTITY_MODE_DUAL' && res.identityMode !== 'IDENTITY_MODE_V2_ONLY') {
    console.warn(`The platform reports identity mode ${res.identityMode}, which is not supported; behaving as dual`);
    return DUAL_FALLBACK;
  }
  return {
    mode: res.identityMode === 'IDENTITY_MODE_V2_ONLY' ? 'v2_only' : 'dual',
    iamBasePath: res.iamBasePath || DUAL_FALLBACK.iamBasePath,
    casdoorUrl: (res.casdoorPublicUrl ?? '').replace(/\/+$/, ''),
  };
}

let identityInfo: Promise<IdentityInfo> | undefined;

/**
 * The platform's identity mode, asked once and kept for the session. It never fails: an unreachable or older
 * platform (without GetServerInfo) is treated as dual, i.e. the v1 API, and a failed call is asked again later.
 */
export function getIdentityInfo(): Promise<IdentityInfo> {
  identityInfo ??= callPlatformV2<ServerInfoResponse>('akp.misc.v2.ServerInfoService/GetServerInfo')
    .then(toIdentityInfo)
    .catch((err) => {
      console.warn('GetServerInfo failed; behaving as dual identity mode', err);
      identityInfo = undefined;
      return DUAL_FALLBACK;
    });
  return identityInfo;
}

export async function isV2Only(): Promise<boolean> {
  return (await getIdentityInfo()).mode === 'v2_only';
}

// iam takes a same-origin path as `return_to`; another origin must be one of iam's allowed return hosts.
function returnToFor(loginUrl: string, returnTo: string): string {
  try {
    const target = new URL(returnTo);
    return target.origin === new URL(loginUrl).origin ? `${target.pathname}${target.search}${target.hash}` : returnTo;
  } catch {
    return returnTo;
  }
}

/** The iam (Casdoor) sign-in page, coming back to `returnTo` (the current page by default). */
export function iamSignInURL(returnTo: string = window.location.href): string {
  const loginUrl = platformURL(iamLoginPath);
  return `${loginUrl}?return_to=${encodeURIComponent(returnToFor(loginUrl, returnTo))}`;
}

/** Ends the iam session. */
export async function iamSignOut(): Promise<void> {
  const { iamBasePath } = await getIdentityInfo();
  await callPlatformV2('iam.identity.v1.SignInService/SignOut', iamBasePath);
}
