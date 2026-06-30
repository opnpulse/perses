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

import { AppBar, Box, Button, Divider, Toolbar } from '@mui/material';
import { useIsLaptopSize, useIsMobileSize } from '../../utils/browser-size';
import { AdminRoute, ConfigRoute } from '../../model/route';
import { useIsAuthEnabled, useIsExplorerEnabled } from '../../context/Config';
import { GlobalProject, useHasPartialPermission } from '../../context/Authorization';
import ObserveLabel from '../logo/ObserveLabel';
import { BannerInfo } from '../BannerInfo';
import { ToolMenu } from './ToolMenu';
import { AccountMenu } from './AccountMenu';
import { ThemeSwitch } from './ThemeSwitch';
import { SearchBar } from './SearchBar/SearchBar';
import AppscodeLogo from '../logo/AppscodeLogo';
import { AppDrawer } from './AppDrawer';
import { useCookies } from 'react-cookie';
import { activeOrganization } from '../../constants/auth-token';

import { GlobalProject, useHasPartialPermission } from '../../context/Authorization';
import { useIsAuthEnabled, useIsExplorerEnabled, useLogo } from '../../context/Config';
import { AdminRoute, ConfigRoute } from '../../model/route';
import { useIsLaptopSize, useIsMobileSize } from '../../utils/browser-size';
import { BannerInfo } from '../BannerInfo';
import PersesLogoCropped from '../logo/PersesLogoCropped';
import WhitePersesLogo from '../logo/WhitePersesLogo';
import { AccountMenu } from './AccountMenu';
import { SearchBar } from './SearchBar/SearchBar';
import { ThemeSwitch } from './ThemeSwitch';
import { ToolMenu } from './ToolMenu';

function NavbarLogo({ isLaptopSize }: { isLaptopSize: boolean }): ReactElement {
  const logo = useLogo();
  // Keep the URL that failed to load, so the Perses logo is used as a fallback until the configured URL changes.
  const [failedURL, setFailedURL] = useState<string>();
  if (logo?.navbar_url && logo.navbar_url !== failedURL) {
    const navbarURL = logo.navbar_url;
    return (
      <Box
        component="img"
        src={navbarURL}
        alt="Home"
        onError={() => setFailedURL(navbarURL)}
        sx={{ width: isLaptopSize ? 130 : 64, height: 32, objectFit: 'contain', objectPosition: 'left' }}
      />
    );
  }
  if (isLaptopSize) {
    return <WhitePersesLogo />;
  }
  return <PersesLogoCropped color="white" width={32} height={32} />;
}

export default function Header(): ReactElement {
  const isLaptopSize = useIsLaptopSize();
  const isMobileSize = useIsMobileSize();
  const isAuthEnabled = useIsAuthEnabled();
  const IsExplorerEnabled = useIsExplorerEnabled();
  const [cookies] = useCookies([activeOrganization]);

  const hasPartialPermission = useHasPartialPermission(['read'], GlobalProject, [
    'GlobalDatasource',
    'GlobalRole',
    'GlobalRoleBinding',
    'GlobalSecret',
    'GlobalVariable',
    'User',
  ]);

  return (
    <AppBar position="relative">
      <Toolbar
        sx={{
          backgroundColor: (theme) => theme.palette.designSystem.blue[700],
          '&': {
            minHeight: '50px',
            paddingLeft: 0,
            paddingRight: 0.75,
          },
        }}
      >
        <Box
          sx={{
            display: 'flex',
            flexDirection: 'row',
            alignItems: 'center',
            width: '100%',
            flexShrink: isMobileSize ? 2 : 1,
            pl: isLaptopSize ? 2 : 0,
            gap: 1,
          }}
        >
          <Button
            component={RouterLink}
            to="/"
            sx={{
              padding: 0,
              minWidth: 30,
            }}
          >
            <AppscodeLogo height={30} width="auto" />
          </Button>
          {isLaptopSize && <ObserveLabel />}
        </Box>
        <SearchBar />
        <Box
          sx={{
            width: '100%',
            flexShrink: isMobileSize ? 2 : 1,
            display: 'flex',
            justifyContent: 'end',
            alignItems: 'center',
            gap: 1,
          }}
        >
          {isAuthEnabled && <AppDrawer activeOrganization={cookies[activeOrganization]} />}
          {isAuthEnabled ? <AccountMenu /> : <ThemeSwitch isAuthEnabled={false} />}
        </Box>
      </Toolbar>
      <BannerInfo />
    </AppBar>
  );
}
