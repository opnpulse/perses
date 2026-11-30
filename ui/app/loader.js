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

// Applies the theme and the branding logo to the loading screen of index.html. It's a separate file and not an
// inline script, because the Content-Security-Policy sent with the pages of the UI blocks the inline scripts.
// index.html loads it after the loading screen, so the elements it updates already exist.
(function () {
  const isDarkTheme = localStorage.getItem('perses-dark-theme-enabled') === 'true';
  if (isDarkTheme) {
    document.getElementById('loader').classList.add('dark-theme');
  }
  fetch('/api/v1/branding')
    .then(function (r) {
      return r.json();
    })
    .then(function (b) {
      if (b && b.logo) {
        var img = document.getElementById('loader-logo');
        img.src = b.logo;
        img.style.display = '';
      }
    })
    .catch(function () {});
})();
