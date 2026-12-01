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

import { useMutation, UseMutationResult, useQuery, useQueryClient, UseQueryResult } from '@tanstack/react-query';
import { fetch, fetchJson } from '@perses-dev/client';
import { useCookies } from 'react-cookie';
import { decodeToken } from 'react-jwt';
import { useEffect, useState } from 'react';
import { useQueryParam } from 'use-query-params';
import buildURL from '../url-builder';
import { HTTPHeader, HTTPMethodGET, HTTPMethodPOST } from '../http';
import { useBrandingFromCache } from '../branding-client';
import { callPlatformV2, isV2Only, platformURL } from '../platform-client';
import { activeOrganization } from '../../constants/auth-token';
import { useCurrentUser } from '../user-client';

export const authResource = 'auth';
const jwtPayload = 'jwtPayload';
const iLikeAce = 'i_like_ace';
const iLikeBytebuilders = 'i_like_bytebuilders';
const redirectQueryParam = 'rd';
const cookieRefreshTime = 500;
const platformOrganizationsResource = '/api/v1/user/settings/organizations';
const platformCSRFCookie = '_csrf';
const platformCSRFHeader = 'X-Csrf-Token';

export interface NativeAuthBody {
  login: string;
  password: string;
}

export interface Metadata {
  name: string;
  createdAt: string;
  updatedAt: string;
  version: number;
  userID: number;
  projectID: number;
  folderID: number;
}

export interface OAuthProvider {
  email: string;
}

export interface NativeProvider {
  password?: string;
}

export interface Spec {
  firstName?: string;
  nativeProvider: NativeProvider;
  oauthProviders: OAuthProvider[];
}

export interface BaseUser {
  kind: string;
  metadata: Metadata;
  spec: Spec;
  user_type?: 'user' | 'org';
  // Only set on the current user, from ACE.
  avatar_url?: string;
}

export type User = BaseUser;
export type Organization = BaseUser;

export function useIsAccessTokenExist(): boolean {
  const [cookies] = useCookies();

  // Don't directly say "false" when cookie disappear as it's removed/recreated directly by refresh mechanism.
  const [debouncedValue, setDebouncedValue] = useState(cookies);
  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedValue(cookies);
    }, cookieRefreshTime);

    return (): void => clearTimeout(timer);
  }, [cookies]);

  // Check if any of these cookies exist
  const hasAuthCookie =
    debouncedValue[activeOrganization] !== undefined ||
    debouncedValue[iLikeAce] !== undefined ||
    debouncedValue[iLikeBytebuilders] !== undefined;

  return hasAuthCookie;
}

export function useRedirectQueryParam(): string {
  const [path] = useQueryParam<string | undefined>(redirectQueryParam);
  return path ?? '/';
}

/**
 * Build a query string with the redirect path. Related with {@link useRedirectQueryParam}
 * @param path original path desired by the user before being redirected to the login page.
 */
export function buildRedirectQueryString(path: string): string {
  return `${redirectQueryParam}=${encodeURIComponent(path)}`;
}

export function refreshToken(): Promise<Response> {
  const url = buildURL({ resource: `${authResource}/refresh`, apiURL: '/api' });
  return fetch(url, {
    method: HTTPMethodPOST,
    headers: HTTPHeader,
  });
}

// Retrieve the currently logged-in user's username. Returns an empty string if the user is not
// logged in
export function useUsername(): string {
  const me = useCurrentUser();
  return me.data?.metadata?.name ?? '';
}

export function useIsLoggedIn(): boolean {
  return !!useUsername();
}

interface Payload {
  iss?: string;
  sub?: string;
  aud?: string[];
  exp?: Date;
  nbf?: Date;
  iat?: Date;
  jti?: string;
}

export function useActiveUser(): string | undefined {
  const [cookies] = useCookies([activeOrganization]);
  return cookies[activeOrganization] || undefined;
}

export function useUserApi(): UseQueryResult<User | null> {
  const user = useActiveUser();

  return useQuery<User | null>({
    queryKey: [],
    queryFn: async () => {
      if (!user) return null;
      const response = await getUser();
      if (!response.ok) {
        throw new Error(`Failed to fetch user: ${response.statusText}`);
      }
      return response.json();
    },
    enabled: !!user,
  });
}

export function useOrganizationList(user: string | undefined): UseQueryResult<Organization[] | null> {
  return useQuery<Organization[] | null>({
    queryKey: [user],
    queryFn: async () => {
      if (!user) return null;
      const response = await getOrganizations(user);
      if (!response.ok) {
        throw new Error(`Failed to fetch organizations: ${response.statusText}`);
      }
      return response.json();
    },
    enabled: !!user,
  });
}

export interface PlatformOrganization {
  id: number;
  username: string;
  full_name?: string;
  avatar_url?: string;
  description?: string;
  website?: string;
  location?: string;
  rancherManagementClusterEndPoint?: string;
  visibility?: string;
  orgType?: number;
}

export function usePlatformOrganizationList(enabled: boolean): UseQueryResult<PlatformOrganization[] | null> {
  const [cookies] = useCookies([platformCSRFCookie]);
  const csrfToken: string | undefined = cookies[platformCSRFCookie];

  return useQuery<PlatformOrganization[] | null>({
    queryKey: [platformOrganizationsResource],
    queryFn: () => getPlatformOrganizations(csrfToken),
    // Used for the billing check (offline installations) and for org avatars in the account menu.
    enabled,
  });
}

// An organization of the v2 API (akp.settings.v2.Organization).
interface PlatformOrganizationV2 {
  id?: string;
  name?: string;
  fullName?: string;
  avatarUrl?: string;
  description?: string;
  website?: string;
  location?: string;
  type?: string;
  rancherManagementClusterEndpoint?: string;
  visibility?: string;
}

// The v1 numbers of the organization types (OrganizationType in b3), keyed by their v2 name.
const orgTypeFromV2: Record<string, number> = {
  ORGANIZATION_TYPE_BASIC: 1,
  ORGANIZATION_TYPE_RANCHER: 2,
  ORGANIZATION_TYPE_CLIENT: 3,
  ORGANIZATION_TYPE_MARKETPLACE: 4,
  ORGANIZATION_TYPE_DBAAS: 5,
};

function fromOrganizationV2(org: PlatformOrganizationV2): PlatformOrganization {
  return {
    id: Number(org.id ?? 0),
    username: org.name ?? '',
    full_name: org.fullName,
    avatar_url: org.avatarUrl,
    description: org.description,
    website: org.website,
    location: org.location,
    rancherManagementClusterEndPoint: org.rancherManagementClusterEndpoint,
    visibility: org.visibility,
    orgType: org.type ? orgTypeFromV2[org.type] : undefined,
  };
}

export async function getPlatformOrganizations(csrfToken?: string): Promise<PlatformOrganization[]> {
  if (await isV2Only()) {
    const res = await callPlatformV2<{ organizations?: PlatformOrganizationV2[] }>(
      'akp.settings.v2.UserOrganizationService/ListOrganizations'
    );
    return (res.organizations ?? []).map(fromOrganizationV2);
  }

  // Platform rejects session-authenticated API calls without a CSRF token (401).
  const headers = csrfToken ? { ...HTTPHeader, [platformCSRFHeader]: csrfToken } : HTTPHeader;
  const response = await fetch(platformURL(platformOrganizationsResource), {
    method: HTTPMethodGET,
    headers,
    // The session cookie must also go along when the platform is on another origin (bb.test:3003 in dev).
    credentials: 'include',
  });
  if (!response.ok) {
    throw new Error(`Failed to fetch platform organizations: ${response.statusText}`);
  }
  return response.json();
}

const BILLING_ORG_TYPE = 6;

export function useShowBilling(): boolean {
  const [cookies] = useCookies([activeOrganization]);
  // Reuse the branding already loaded by the app rather than requesting it again.
  const branding = useBrandingFromCache();

  const activeOrg = cookies[activeOrganization];
  const isOfflineInstaller = branding?.isOfflineInstaller === true;
  const { data: organizations } = usePlatformOrganizationList(isOfflineInstaller && !!activeOrg);

  if (!activeOrg || !isOfflineInstaller) {
    return false;
  }
  return (organizations ?? []).some((org) => org.username === activeOrg && org.orgType === BILLING_ORG_TYPE);
}

export function useAuthToken(): UseQueryResult<Payload | null> {
  const [cookies] = useCookies();
  const partialToken = cookies[jwtPayload];
  const fakeSignature = 'SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c';
  return useQuery({
    queryKey: ['jwt'],
    queryFn: () => decodeToken<Payload>(`${partialToken}.${fakeSignature}`),
    enabled: !!partialToken,
  });
}

export function useNativeAuthMutation(): UseMutationResult<void, Error, NativeAuthBody> {
  const queryClient = useQueryClient();
  return useMutation<void, Error, NativeAuthBody>({
    mutationKey: [authResource],
    mutationFn: (body: NativeAuthBody) => {
      return nativeAuth(body);
    },
    onSuccess: () => {
      return queryClient.invalidateQueries({ queryKey: [authResource] });
    },
  });
}

export function nativeAuth(body: NativeAuthBody): Promise<void> {
  const url = buildURL({ resource: `${authResource}/providers/native/login`, apiURL: '/api' });
  return fetchJson<void>(url, {
    method: HTTPMethodPOST,
    headers: HTTPHeader,
    body: JSON.stringify(body),
  });
}

export function getOrganizations(user: string): Promise<Response> {
  const url = buildURL({ resource: `users/${user}/orgs` });
  return fetch(url, {
    method: HTTPMethodGET,
    headers: HTTPHeader,
  });
}

export function getUser(): Promise<Response> {
  const url = buildURL({ resource: `user` });
  return fetch(url, {
    method: HTTPMethodGET,
    headers: HTTPHeader,
  });
}
