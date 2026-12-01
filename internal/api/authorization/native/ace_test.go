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

package native

import (
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// b3's v2 API compresses its answer when the request accepts gzip. The browser's Accept-Encoding must not
// reach it, otherwise the Go client gets a gzip body it doesn't decompress.
func TestLoginWithAceV2DecodesCompressedAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v2/akp.user.v2.UserService/GetAuthenticatedUser", r.URL.Path)
		assert.Equal(t, "csrf-token", r.Header.Get("X-Csrf-Token"))
		body := `{"user":{"username":"admin","fullName":"Admin","siteAdmin":true}}`
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			_, _ = w.Write([]byte(body))
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write([]byte(body))
		_ = gz.Close()
	}))
	defer server.Close()

	browserReq := httptest.NewRequest(http.MethodGet, "/observe/api/v1/user", nil)
	browserReq.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
	browserReq.AddCookie(&http.Cookie{Name: "akp_iam_session", Value: "session"})
	browserReq.AddCookie(&http.Cookie{Name: "_csrf", Value: "csrf-token"})

	user, err := loginWithAceV2(browserReq, server.URL)
	require.NoError(t, err)
	assert.Equal(t, "admin", user.UserName)
	assert.True(t, user.IsAdmin)
}
