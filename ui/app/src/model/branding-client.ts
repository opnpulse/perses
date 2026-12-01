// Copyright 2025 The Perses Authors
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

import { useQuery, UseQueryOptions, UseQueryResult } from '@tanstack/react-query';
import { fetchJson, StatusError } from '@perses-dev/client';
import { callPlatformV2, isV2Only, platformURL } from './platform-client';

const resource = '/api/v1/branding';

export interface Branding {
  appName?: string;
  favicons?: {
    favicon16x16?: string;
    favicon32x32?: string;
    favicon96x96?: string;
    favicon196X196?: string;
  };
  logo?: string;
  primaryColor?: string;
  runMode?: string;
  showAppTag?: boolean;
  isOfflineInstaller?: boolean;
}

type BrandingOptions = Omit<UseQueryOptions<Branding, StatusError>, 'queryKey' | 'queryFn'>;

export function useBranding(options?: BrandingOptions): UseQueryResult<Branding, StatusError> {
  return useQuery<Branding, StatusError>({
    queryKey: [resource],
    queryFn: () => {
      return fetchBranding();
    },
    ...options,
  });
}

export function useBrandingFromCache(): Branding | undefined {
  const { data } = useQuery<Branding, StatusError>({
    queryKey: [resource],
    queryFn: fetchBranding,
    enabled: false,
  });
  return data;
}

// The branding of the v2 API (akp.branding.v2.GetBrandingResponse).
interface BrandingV2 {
  logo?: string;
  favicons?: {
    favicon16?: string;
    favicon32?: string;
    favicon96?: string;
    favicon196?: string;
  };
  primaryColor?: string;
  runMode?: string;
  offlineInstaller?: boolean;
  showAppTag?: boolean;
  appName?: string;
}

function fromBrandingV2(b: BrandingV2): Branding {
  return {
    appName: b.appName,
    favicons: b.favicons && {
      favicon16x16: b.favicons.favicon16,
      favicon32x32: b.favicons.favicon32,
      favicon96x96: b.favicons.favicon96,
      favicon196X196: b.favicons.favicon196,
    },
    logo: b.logo,
    primaryColor: b.primaryColor,
    runMode: b.runMode,
    showAppTag: b.showAppTag,
    isOfflineInstaller: b.offlineInstaller === true,
  };
}

export async function fetchBranding(): Promise<Branding> {
  if (await isV2Only()) {
    return fromBrandingV2(await callPlatformV2<BrandingV2>('akp.branding.v2.BrandingService/GetBranding'));
  }
  return fetchJson<Branding>(platformURL(resource));
}

// Kept here for the existing imports; it lives with the other platform helpers.
export { platformURL };
