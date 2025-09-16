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

package proxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/perses/perses/internal/api/authorization"
	"github.com/perses/perses/internal/api/crypto"
	"github.com/perses/perses/internal/api/impl/proxy/common"
	"github.com/perses/perses/internal/api/impl/proxy/http"
	"github.com/perses/perses/internal/api/impl/proxy/sql"
	apiinterface "github.com/perses/perses/internal/api/interface"
	"github.com/perses/perses/internal/api/interface/v1/dashboard"
	"github.com/perses/perses/internal/api/interface/v1/datasource"
	"github.com/perses/perses/internal/api/interface/v1/globaldatasource"
	"github.com/perses/perses/internal/api/interface/v1/globalsecret"
	"github.com/perses/perses/internal/api/interface/v1/project"
	"github.com/perses/perses/internal/api/interface/v1/secret"
	"github.com/perses/perses/internal/api/netguard"
	"github.com/perses/perses/internal/api/route"
	"github.com/perses/perses/internal/api/secretfile"
	"github.com/perses/perses/internal/api/utils"
	"github.com/perses/perses/pkg/model/api/config"
	v1 "github.com/perses/perses/pkg/model/api/v1"
	datasourcev1 "github.com/perses/perses/pkg/model/api/v1/datasource"
	"github.com/perses/perses/pkg/model/api/v1/role"
	datasourceSpec "github.com/perses/spec/go/datasource"
	datasourceHTTP "github.com/perses/spec/go/datasource/proxy/http"
	datasourceSQL "github.com/perses/spec/go/datasource/proxy/sql"
	"github.com/sirupsen/logrus"
)

var _ = json.Unmarshaler(&unsavedProxyBody{})

// unsavedProxyBody is the body of the request when the datasource is not saved yet.
// It contains the body of the request and the datasource spec, which is used to build the proxy rather than
// retrieving the datasource from the database.
type unsavedProxyBody struct {
	Method string              `json:"method" yaml:"method"`
	Body   []byte              `json:"body,omitempty" yaml:"body"`
	Spec   datasourceSpec.Spec `json:"spec" yaml:"spec"`
}

func (u *unsavedProxyBody) UnmarshalJSON(data []byte) error {
	type Alias unsavedProxyBody
	aux := Alias{}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	if aux.Method == "" {
		return fmt.Errorf("missing field 'method'")
	}

	if aux.Method != http.MethodGet && aux.Method != http.MethodPost && aux.Method != http.MethodPut && aux.Method != http.MethodDelete {
		return fmt.Errorf("invalid method %q", aux.Method)
	}

	if _, _, err := datasourcev1.ValidateAndExtract(aux.Spec.Plugin.Spec); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}

	*u = unsavedProxyBody(aux)
	return nil
}

// handleBindError returns the error of echo.Context.Bind with the reason why the body is invalid as message, like the
// validation errors of UnmarshalJSON (e.g. "missing field 'method'"). echo wraps this reason in an *echo.HTTPError
// whose message is only "Bad Request", and its error handler doesn't send the wrapped errors to the client.
func handleBindError(err error) error {
	var httpErr *echo.HTTPError
	if errors.As(err, &httpErr) && httpErr.Unwrap() != nil {
		return echo.NewHTTPError(httpErr.Code, httpErr.Unwrap().Error())
	}
	return err
}

func (u *unsavedProxyBody) setRequestParams(ctx *echo.Context) {
	req := ctx.Request()
	req.Method = u.Method

	if len(u.Body) > 0 {
		req.Body = io.NopCloser(strings.NewReader(string(u.Body)))
	} else {
		req.Body = nil
	}

	req.ContentLength = int64(len(u.Body))

	ctx.SetRequest(req)
}

const unsavedDatasourceDefaultName = "unsaved-datasource"

type endpoint struct {
	cfg          config.DatasourceConfig
	project      project.DAO
	dashboard    dashboard.DAO
	secret       secret.DAO
	globalSecret globalsecret.DAO
	dts          datasource.DAO
	globalDTS    globaldatasource.DAO
	crypto       crypto.Crypto
	authz        authorization.Authorization
}

func New(cfg config.DatasourceConfig, projectDAO project.DAO, dashboardDAO dashboard.DAO, secretDAO secret.DAO, globalSecretDAO globalsecret.DAO,
	dtsDAO datasource.DAO, globalDtsDAO globaldatasource.DAO, crypto crypto.Crypto, authz authorization.Authorization) route.Endpoint {
	return &endpoint{
		cfg:          cfg,
		project:      projectDAO,
		dashboard:    dashboardDAO,
		secret:       secretDAO,
		globalSecret: globalSecretDAO,
		dts:          dtsDAO,
		globalDTS:    globalDtsDAO,
		crypto:       crypto,
		authz:        authz,
	}
}

func (e *endpoint) CollectRoutes(g *route.Group) {
	ownerPrefix := fmt.Sprintf("/%s/:%s", utils.PathOwner, utils.ParamOwner)
	if !e.cfg.Global.Disable {
		g.ANY(fmt.Sprintf("/%s/:%s", utils.PathGlobalDatasource, utils.ParamName), e.proxySavedGlobalDatasource, false)
		g.ANY(fmt.Sprintf("/%s/:%s/*", utils.PathGlobalDatasource, utils.ParamName), e.proxySavedGlobalDatasource, false)

		g.POST(fmt.Sprintf("/%s/%s", utils.PathUnsaved, utils.PathGlobalDatasource), e.proxyUnsavedGlobalDatasource, false)
		g.POST(fmt.Sprintf("/%s/%s/*", utils.PathUnsaved, utils.PathGlobalDatasource), e.proxyUnsavedGlobalDatasource, false)
	}
	if !e.cfg.Project.Disable {
		g.ANY(fmt.Sprintf(ownerPrefix+"/%s/:%s/%s/:%s", utils.PathProject, utils.ParamProject, utils.PathDatasource, utils.ParamName), e.proxySavedProjectDatasource, false)
		g.ANY(fmt.Sprintf(ownerPrefix+"/%s/:%s/%s/:%s/*", utils.PathProject, utils.ParamProject, utils.PathDatasource, utils.ParamName), e.proxySavedProjectDatasource, false)

		g.POST(fmt.Sprintf(ownerPrefix+"/%s/%s/:%s/%s", utils.PathUnsaved, utils.PathProject, utils.ParamProject, utils.PathDatasource), e.proxyUnsavedProjectDatasource, false)
		g.POST(fmt.Sprintf(ownerPrefix+"/%s/%s/:%s/%s/*", utils.PathUnsaved, utils.PathProject, utils.ParamProject, utils.PathDatasource), e.proxyUnsavedProjectDatasource, false)
	}
	if !e.cfg.DisableLocal {
		g.ANY(fmt.Sprintf("/%s/:%s/%s/:%s/%s/:%s", utils.PathProject, utils.ParamProject, utils.PathDashboard, utils.ParamDashboard, utils.PathDatasource, utils.ParamName), e.proxySavedDashboardDatasource, false)
		g.ANY(fmt.Sprintf("/%s/:%s/%s/:%s/%s/:%s/*", utils.PathProject, utils.ParamProject, utils.PathDashboard, utils.ParamDashboard, utils.PathDatasource, utils.ParamName), e.proxySavedDashboardDatasource, false)

		g.POST(fmt.Sprintf("/%s/%s/:%s/%s/:%s/%s", utils.PathUnsaved, utils.PathProject, utils.ParamProject, utils.PathDashboard, utils.ParamDashboard, utils.PathDatasource), e.proxyUnsavedDashboardDatasource, false)
		g.POST(fmt.Sprintf("/%s/%s/:%s/%s/:%s/%s/*", utils.PathUnsaved, utils.PathProject, utils.ParamProject, utils.PathDashboard, utils.ParamDashboard, utils.PathDatasource), e.proxyUnsavedDashboardDatasource, false)
	}
}

func (e *endpoint) checkPermission(ctx *echo.Context, projectName string, scope role.Scope, action role.Action) error {
	if !e.authz.IsEnabled() {
		return nil
	}

	if role.IsGlobalScope(scope) {
		if ok := e.authz.HasPermission(ctx, action, v1.WildcardProject, scope); !ok {
			return apiinterface.HandleForbiddenError(fmt.Sprintf("missing '%s' global permission for '%s' kind", action, scope))
		}
		return nil
	}

	if ok := e.authz.HasPermission(ctx, action, projectName, scope); !ok {
		return apiinterface.HandleForbiddenError(fmt.Sprintf("missing '%s' permission in '%s' project for '%s' kind", action, projectName, scope))
	}

	return nil
}

// forwardCallerAuthorization returns true if the Authorization header sent by the caller can be forwarded to the datasource.
// When the native authorization is enabled, the Authorization header contains the Perses session token of the caller
// (directly set by the client or built from the session cookies). It must never reach the datasource,
// otherwise anyone controlling or observing the datasource would be able to impersonate the caller.
// When the authorization is delegated (i.e. Kubernetes), the header contains the token provided by the external
// authentication layer, and it is kept as is to not break deployments relying on it to query the datasource.
// When the authentication is disabled, the header is not a Perses credential and is kept as is.
func (e *endpoint) forwardCallerAuthorization() bool {
	if e.authz == nil {
		return false
	}
	return !e.authz.IsEnabled() || !e.authz.IsNativeAuthz()
}

// proxy serves a request to a datasource. There is one implementation per kind of datasource proxy
// (see the httpproxy and sqlproxy packages).
type proxy interface {
	Serve(c *echo.Context) error
}

// newProxy builds the proxy matching the kind of the datasource.
// transportKey identifies the saved datasource in the transport cache. It must be empty for unsaved datasources,
// so their (one-off) transport is not cached.
func (e *endpoint) newProxy(datasourceName, projectName, transportKey string, spec datasourceSpec.Spec, path string,
	retrieveSecret func(name string) (*v1.SecretSpec, error)) (proxy, error) {
	cfg, kind, err := datasourcev1.ValidateAndExtract(spec.Plugin.Spec)
	if err != nil {
		logrus.WithError(err).WithFields(map[string]interface{}{
			common.DatasourceFieldLog: datasourceName,
			common.ProjectFieldLog:    common.ProjectForLog(projectName),
		}).Error("unable to build or find the config in the datasource spec")
		return nil, echo.NewHTTPError(http.StatusBadGateway, "unable to build or find the config")
	}

	// The destination is verified before anything else, in particular before decrypting the secret.
	// It covers the saved datasources (that could have been stored before the policy was enforced or changed)
	// as well as the unsaved ones coming from the request body.
	if validateErr := e.guard.ValidateProxyConfig(cfg, kind); validateErr != nil {
		entry := logrus.WithError(validateErr).WithFields(map[string]interface{}{
			common.DatasourceFieldLog: datasourceName,
			common.ProjectFieldLog:    common.ProjectForLog(projectName),
		})
		const msg = "the datasource destination is not allowed"
		if len(transportKey) == 0 {
			// Unsaved datasource: the spec comes from the request body.
			// Logging at debug level avoids letting any user flood the logs.
			entry.Debug(msg)
		} else {
			entry.Warning(msg)
		}
		if netguard.IsDenied(validateErr) {
			return nil, apiinterface.HandleForbiddenError(validateErr.Error())
		}
		return nil, apiinterface.HandleBadRequestError(validateErr.Error())
	}

	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	loadSecret := func(name string) (*v1.SecretSpec, error) {
		scrt, retrieveErr := retrieveSecret(name)
		if retrieveErr != nil {
			return nil, retrieveErr
		}
		if _, decryptErr := e.crypto.Decrypt(scrt); decryptErr != nil {
			logrus.WithError(decryptErr).WithFields(map[string]interface{}{
				common.DatasourceFieldLog: datasourceName,
				common.ProjectFieldLog:    common.ProjectForLog(projectName),
			}).Error("unable to decrypt the datasource secret")
			return nil, apiinterface.InternalError
		}
		// Defense in depth: the secret might have been stored before the file restriction was enforced
		// (or the allowed directories changed since). Never read a file that is not explicitly allowed.
		if validateErr := e.fileValidator.ValidateSpec(scrt); validateErr != nil {
			logrus.WithError(validateErr).WithFields(map[string]interface{}{
				common.DatasourceFieldLog: datasourceName,
				common.ProjectFieldLog:    common.ProjectForLog(projectName),
			}).Warning("the datasource secret references a file that is not allowed")
			return nil, apiinterface.HandleForbiddenError(fmt.Sprintf("secret %q references a file that is not allowed", name))
		}
		return scrt, nil
	}

	var scrt *v1.SecretSpec
	var pr proxy
	var buildErr error

	switch kind {
	case datasourceHTTP.ProxyKindName:
		httpConfig := cfg.(*datasourceHTTP.Config)
		if len(httpConfig.Secret) > 0 {
			scrt, err = loadSecret(httpConfig.Secret)
			if err != nil {
				return nil, err
			}
		}
		pr, buildErr = httpproxy.New(httpproxy.Proxy{
			Config:                     httpConfig,
			DatasourceName:             datasourceName,
			Path:                       path,
			Secret:                     scrt,
			Guard:                      e.guard,
			TokenRefresher:             e.tokenRefresher,
			Transports:                 e.transports,
			TransportKey:               transportKey,
			ProxyConfig:                e.cfg.Proxy.HTTP,
			ForwardCallerAuthorization: e.forwardCallerAuthorization(),
			EnableTracing:              e.enableTracing,
		})
	case datasourceSQL.ProxyKindName:
		sqlConfig := cfg.(*datasourceSQL.Config)
		if len(sqlConfig.Secret) > 0 {
			scrt, err = loadSecret(sqlConfig.Secret)
			if err != nil {
				return nil, err
			}
		}
		pr, buildErr = sqlproxy.New(sqlproxy.Proxy{
			Config:  sqlConfig,
			Name:    datasourceName,
			Project: projectName,
			Path:    path,
			Secret:  scrt,
			Guard:   e.guard,
		})
	default:
		return nil, errors.New("no proxy kind found")
	}
}

type httpProxy struct {
	config         *datasourceHTTP.Config
	secret         *v1.SecretSpec
	datasourceName string
	path           string
}

func (h *httpProxy) logWithDefaultEntry() *logrus.Entry {
	return logrus.WithFields(map[string]interface{}{
		datasourceFieldLog: h.datasourceName,
		"url":              h.config.URL.String(),
	})
}

func (h *httpProxy) serve(c echo.Context) error {
	req := c.Request()
	res := c.Response()

	isAllowed := false
	for _, allowedEndpoint := range h.config.AllowedEndpoints {
		if allowedEndpoint.Method == req.Method && len(allowedEndpoint.EndpointPattern.FindAllString(h.path, -1)) > 0 {
			isAllowed = true
			break
		}
	}

	if len(h.config.AllowedEndpoints) > 0 && !isAllowed {
		return apiinterface.HandleForbiddenError(fmt.Sprintf("you are not allowed to use this endpoint %q with the HTTP method %s", h.path, req.Method))
	}

	if err := h.prepareRequest(c); err != nil {
		h.logWithDefaultEntry().WithError(err).Error("unable to prepare the HTTP request")
		return apiinterface.InternalError
	}

	// --- NEW CODE: Add X-Csrf-Token if _csrf cookie exists ---
	for _, cookie := range req.Cookies() {
		if cookie.Name == "_csrf" {
			req.Header.Set("X-Csrf-Token", cookie.Value)
			break
		}
	}

	// redirect the request to the datasource
	req.URL.Path = h.path
	h.logWithDefaultEntry().WithField("path", h.path).Debug("request will be redirected to datasource")

	// Set up the proxy
	var proxyErr error
	reverseProxy := httputil.NewSingleHostReverseProxy(h.config.URL.URL)
	reverseProxy.ErrorHandler = func(_ http.ResponseWriter, _ *http.Request, err error) {
		h.logWithDefaultEntry().WithError(err).Errorf("error proxying, remote unreachable: err=%v", err)
		proxyErr = err
	}
	// use a dedicated HTTP transport to avoid any TLS encryption issues
	var transportErr error
	reverseProxy.Transport, transportErr = h.prepareTransport()
	if transportErr != nil {
		return transportErr
	}
	// Reverse proxy request.
	reverseProxy.ServeHTTP(res, req)
	// Return any error handled during proxying request.
	if proxyErr != nil {
		// we need to wrap the error with an Echo Error,
		// otherwise the error will be hidden by the middleware "middleware.HandleError".
		status := res.Status
		if status < 400 {
			// if there is an error and the status code doesn't match the error, then let's use a default one
			status = 500
		}
		return echo.NewHTTPError(status, proxyErr.Error())
	}
	return nil
}

func (h *httpProxy) prepareRequest(c echo.Context) error {
	req := c.Request()
	// We have to modify the HOST of the request to match the host of the targetURL
	// So far I'm not sure to understand exactly why. However, if you are going to remove it, be sure of what you are doing.
	// It has been done to fix an error returned by Openshift itself saying the target doesn't exist.
	// Since we are using HTTP/1, setting the HOST is setting also a header, so if the host and the header are different,
	// then maybe it is blocked by the Openshift router.
	req.Host = h.config.URL.Host
	// Fix header
	if len(req.Header.Get(echo.HeaderXRealIP)) == 0 {
		req.Header.Set(echo.HeaderXRealIP, c.RealIP())
	}
	if len(req.Header.Get(echo.HeaderXForwardedProto)) == 0 {
		req.Header.Set(echo.HeaderXForwardedProto, c.Scheme())
	}
	// set header according to the configuration
	if len(h.config.Headers) > 0 {
		for k, v := range h.config.Headers {
			if k == echo.HeaderAuthorization {
				// Authorization header cannot be overwritten by the public configuration.
				// It must be set using the Secret configuration.
				// It will avoid leaking credentials and user to be able to set them directly in the datasource configuration.
				//
				// The verification is not done during the validation of the datasource configuration because this is up to the Observability vendor to decide how it wants to manage its datasource configuration.
				// For Perses, we don't want to allow users to set the Authorization header directly in the datasource configuration because we have created a dedicated object to handle sensitive information: the Secret.
				// But other vendors might have different policies about it and might want to allow it.
				logrus.Infof("Datasource %s has Authorization header in its configuration. This is not allowed and will be ignored. Use Secret object to set Authorization header.", h.datasourceName)
				continue
			}
			req.Header.Set(k, v)
		}
	}
	return h.setupAuthentication(req)
}

func (h *httpProxy) setupAuthentication(req *http.Request) error {
	if h.secret == nil {
		return nil
	}
	basicAuth := h.secret.BasicAuth
	if basicAuth != nil {
		password, err := basicAuth.GetPassword()
		if err != nil {
			return err
		}
		req.SetBasicAuth(basicAuth.Username, password)
	}
	authz := h.secret.Authorization
	if authz != nil {
		credential, err := authz.GetCredentials()
		if err != nil {
			return err
		}
		req.Header.Set(echo.HeaderAuthorization, fmt.Sprintf("%s %s", authz.Type, credential))
	}
	oauth := h.secret.OAuth
	if oauth != nil {
		token, err := h.getToken(req.Context(), oauth)
		if err != nil {
			return err
		}
		req.Header.Set(echo.HeaderAuthorization, fmt.Sprintf("Bearer %s", token.AccessToken))
	}

	return nil
}

// getToken exchanges the client credentials for an access token,
// from the OAuth 2.0 provider.
func (h *httpProxy) getToken(ctx context.Context, oauth *secretModel.OAuth) (*oauth2.Token, error) {
	transport, err := h.prepareTransport()
	if err != nil {
		return nil, err
	}

	httpClient := &http.Client{
		Transport: transport,
	}

	// add our http client with tls config
	newCtx := context.WithValue(ctx, oauth2.HTTPClient, httpClient)

	clientSecret, err := oauth.GetClientSecret()
	if err != nil {
		return nil, fmt.Errorf("unable to get client secret: %s", err)
	}

	// Create a new client credentials Config
	conf := &clientcredentials.Config{
		ClientID:       oauth.ClientID,
		ClientSecret:   clientSecret,
		TokenURL:       oauth.TokenURL,
		Scopes:         oauth.Scopes,
		EndpointParams: oauth.EndpointParams,
		AuthStyle:      oauth2.AuthStyle(oauth.AuthStyle),
	}

	// Use the Token method to retrieve the token
	token, err := conf.Token(newCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to get token: %w", err)
	}

	if !token.Valid() {
		// APIs like GitHub might return an invalid token without error
		return nil, errors.New("invalid token received")
	}

	return token, err
}

func (h *httpProxy) prepareTransport() (*http.Transport, error) {
	tlsConfig, err := h.prepareTLSConfig()
	if err != nil {
		h.logWithDefaultEntry().WithError(err).Error("unable to build the tls config")
		return nil, echo.NewHTTPError(http.StatusBadGateway, "unable build the tls config")
	}
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   true,
		TLSClientConfig:     tlsConfig,
	}, nil
}

func (h *httpProxy) prepareTLSConfig() (*tls.Config, error) {
	if h.secret == nil {
		return &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13}, nil
	}
	return h.secret.TLSConfig.BuildTLSConfig()
}

type sqlQuery struct {
	Query string `json:"query"`
}

type sqlProxy struct {
	config   *datasourceSQL.Config
	secret   *v1.SecretSpec
	name     string
	project  string
	path     string
	username string
	password string
}

func (s *sqlProxy) logWithDefaultEntry() *logrus.Entry {
	return logrus.WithFields(map[string]interface{}{
		datasourceFieldLog: s.name,
		projectFieldLog:    projectForLog(s.project),
	})
}

func (s *sqlProxy) serve(c echo.Context) error {
	r := c.Request()

	// if this isn't a POST request don't perform the SQL query
	if r.Method != http.MethodPost {
		s.logWithDefaultEntry().WithField("method", r.Method).Error("SQL proxy requires POST request method when using SQLProxy kind")
		return echo.NewHTTPError(http.StatusMethodNotAllowed, fmt.Sprintf("you are not allowed to use this endpoint %q with the HTTP method %s", s.path, r.Method))
	}

	// Validate query is read-only before proceeding
	q := &sqlQuery{}
	if err := json.NewDecoder(r.Body).Decode(q); err != nil {
		s.logWithDefaultEntry().WithError(err).Error("unable to decode the query body")
		return apiinterface.HandleBadRequestError(err.Error())
	}

	// Sanitize and validate that the query is read-only (SELECT only) to prevent data modification
	// The cleaned query (without comments) is used for both validation and execution
	cleanQuery, isValid := sanitizeAndValidateQuery(q.Query)
	if !isValid {
		s.logWithDefaultEntry().WithField("query", q.Query).Error("rejected query with write operations; only SELECT queries are allowed through the SQL proxy")
		return apiinterface.HandleBadRequestError("only SELECT queries are allowed through the SQL proxy")
	}

	// add password if provided
	if err := s.setupAuthentication(); err != nil {
		s.logWithDefaultEntry().WithError(err).Error("unable to setup authentication")
		return apiinterface.InternalError
	}

	// add tls.Config
	tlsConfig, err := s.prepareTLSConfig()
	if err != nil {
		s.logWithDefaultEntry().WithError(err).Error("unable to build the tls config")
		return apiinterface.InternalError
	}

	// get the correct SQL driver for address and open connection
	db, err := s.sqlOpen(tlsConfig)
	if err != nil {
		s.logWithDefaultEntry().WithError(err).WithField("driver", s.config.Driver).Error("unable to open the database")
		return apiinterface.InternalError
	}
	defer func(db *sql.DB) {
		if err = db.Close(); err != nil {
			s.logWithDefaultEntry().WithError(err).Error("unable to close the database")
		}
	}(db)

	// Execute the cleaned query (without comments) for safety
	rows, err := db.QueryContext(r.Context(), cleanQuery)
	if err != nil {
		s.logWithDefaultEntry().WithError(err).WithField("query", cleanQuery).Error("unable to execute the query")
		return apiinterface.InternalError
	}
	defer func(rows *sql.Rows) {
		if err = rows.Close(); err != nil {
			s.logWithDefaultEntry().WithError(err).Error("unable to close rows")
		}
	}(rows)

	// write the SQL query result as JSON (for frontend consumption)
	if err = writeJSONResponse(c, rows, s.name, s.project); err != nil {
		s.logWithDefaultEntry().WithError(err).Error("unable to write the query result")
		return apiinterface.InternalError
	}

	return nil
}

func (s *sqlProxy) setupAuthentication() error {
	if s.secret == nil {
		return nil
	}

	basicAuth := s.secret.BasicAuth
	if basicAuth != nil {
		password, err := basicAuth.GetPassword()
		if err != nil {
			return err
		}
		s.username = basicAuth.Username
		s.password = password
	}

	return nil
}

func (s *sqlProxy) prepareTLSConfig() (*tls.Config, error) {
	if s.secret == nil {
		return &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13}, nil
	}
	return s.secret.TLSConfig.BuildTLSConfig()
}

// SQLOpen opens a database specified by its database driver in the address
func (s *sqlProxy) sqlOpen(tlsConfig *tls.Config) (*sql.DB, error) {
	switch s.config.Driver {
	case datasourceSQL.DriverMySQL, datasourceSQL.DriverMariaDB:
		return s.openMySQL(tlsConfig)
	case datasourceSQL.DriverPostgreSQL:
		return s.openPostgres(tlsConfig)
	default:
		return nil, fmt.Errorf("unsupported database driver: %s", s.config.Driver)
	}
}

// open mySQL specific database connection
func (s *sqlProxy) openMySQL(tlsConfig *tls.Config) (*sql.DB, error) {
	mysqlConfig := mysql.Config{
		Net:    "tcp",
		Addr:   s.config.Host,
		DBName: s.config.Database,
	}

	if s.username != "" {
		mysqlConfig.User = s.username
	}

	if s.password != "" {
		mysqlConfig.Passwd = s.password
	}

	// Use MariaDB config if a driver is MariaDB, otherwise use MySQL config
	driverConfig := s.config.MySQL
	if s.config.MariaDB != nil {
		driverConfig = s.config.MariaDB
	}

	if driverConfig != nil {
		readTimeout, _ := common.ParseDuration(string(driverConfig.ReadTimeout))
		writeTimeout, _ := common.ParseDuration(string(driverConfig.WriteTimeout))
		mysqlConfig.Params = driverConfig.Params
		mysqlConfig.MaxAllowedPacket = driverConfig.MaxAllowedPacket
		mysqlConfig.ReadTimeout = time.Duration(readTimeout)
		mysqlConfig.WriteTimeout = time.Duration(writeTimeout)
	}

	if tlsConfig != nil {
		if s.project == "" {
			s.project = "global"
		}
		tlsConfigName := fmt.Sprintf("%s-%s-tls", s.project, s.name)
		if err := mysql.RegisterTLSConfig(tlsConfigName, tlsConfig); err != nil {
			return nil, err
		}
		mysqlConfig.TLSConfig = tlsConfigName
	}

	db, dbErr := sql.Open(string(datasourceSQL.DriverMySQL), mysqlConfig.FormatDSN())
	if dbErr != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", dbErr)
	}
	return db, nil
}

// open postgres specific database connection
func (s *sqlProxy) openPostgres(tlsConfig *tls.Config) (*sql.DB, error) {
	// build the postgres DSN for pgx to parse
	u := &url.URL{
		Scheme: "postgres",
		Host:   s.config.Host,
		// The database needs a '/' prefix
		Path: "/" + s.config.Database,
	}

	if s.username != "" && s.password == "" {
		u.User = url.User(s.username)
	}

	if s.username != "" && s.password != "" {
		u.User = url.UserPassword(s.username, s.password)
	}

	query := url.Values{}

	// set the default max connections to 100
	query.Set("pool_max_conns", "100")

	if s.config.Postgres == nil {
		s.config.Postgres = &datasourceSQL.PostgresConfig{}
	}

	if s.config.Postgres.Options != "" {
		query.Set("options", s.config.Postgres.Options)
	}

	if s.config.Postgres.PrepareThreshold != nil {
		query.Set("prepareThreshold", fmt.Sprintf("%d", *s.config.Postgres.PrepareThreshold))
	}

	if len(s.config.Postgres.ConnectTimeout) > 0 && s.config.Postgres.ConnectTimeout != "0" {
		query.Set("connect_timeout", string(s.config.Postgres.ConnectTimeout))
	}

	if s.config.Postgres.SSLMode != "" {
		query.Set("sslmode", string(s.config.Postgres.SSLMode))
	}

	u.RawQuery = query.Encode()

	pgxConfig, parseErr := pgxpool.ParseConfig(u.String())
	if parseErr != nil {
		logrus.WithError(parseErr).Error("failed to parse postgres address")
		return nil, parseErr
	}

	if s.config.Postgres.MaxConns != 0 {
		pgxConfig.MaxConns = s.config.Postgres.MaxConns
	}

	if tlsConfig != nil {
		if s.config.Postgres.SSLMode == "" || s.config.Postgres.SSLMode == datasourceSQL.SSLModeDisable {
			return nil, errors.New("cannot use custom TLSConfig with sslmode=disable")
		}
		pgxConfig.ConnConfig.TLSConfig = tlsConfig
	}

	db := stdlib.OpenDB(*pgxConfig.ConnConfig)

	return db, nil
}

// SQLColumnMetadata represents metadata for a single column in SQL result
type SQLColumnMetadata struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// SQLRow represents a single row in an SQL result with column name to value mapping
type SQLRow map[string]any

// SQLResponse represents the complete SQL query response
type SQLResponse struct {
	Columns []SQLColumnMetadata `json:"columns"`
	Rows    []SQLRow            `json:"rows"`
}

func writeJSONResponse(c echo.Context, rows *sql.Rows, datasourceName, projectName string) error {
	cols, err := rows.Columns()
	if err != nil {
		logrus.WithError(err).WithFields(map[string]interface{}{
			datasourceFieldLog: datasourceName,
			projectFieldLog:    projectForLog(projectName),
		}).Error("unable to get columns from query result")
		return apiinterface.InternalError
	}

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		logrus.WithError(err).WithFields(map[string]interface{}{
			datasourceFieldLog: datasourceName,
			projectFieldLog:    projectForLog(projectName),
		}).Error("unable to get column types from query result")
		return apiinterface.InternalError
	}

	// Build column metadata using proper struct
	columns := make([]SQLColumnMetadata, len(cols))
	for i, col := range cols {
		columns[i] = SQLColumnMetadata{
			Name: col,
			Type: colTypes[i].DatabaseTypeName(),
		}
	}

	// Create a slice of interface{} to hold the column values
	values := make([]any, len(cols))
	// Create a slice of interface{} pointers to hold references to actual column values
	scanArgs := make([]any, len(cols))
	for i := range values {
		scanArgs[i] = &values[i]
	}

	// Collect all rows using a proper struct
	rowsData := make([]SQLRow, 0)
	for rows.Next() {
		err = rows.Scan(scanArgs...)
		if err != nil {
			logrus.WithError(err).WithFields(map[string]interface{}{
				datasourceFieldLog: datasourceName,
				projectFieldLog:    projectForLog(projectName),
			}).Error("unable to scan row from query result")
			return apiinterface.InternalError
		}

		row := make(SQLRow)
		for i, col := range cols {
			val := values[i]
			if val == nil {
				row[col] = nil
			} else {
				// Convert []byte to string for better JSON serialization
				if b, ok := val.([]byte); ok {
					row[col] = string(b)
				} else {
					row[col] = val
				}
			}
		}
		rowsData = append(rowsData, row)
	}

	// Build response using a proper struct
	response := SQLResponse{
		Columns: columns,
		Rows:    rowsData,
	}

	// Set Content-Type and write JSON response
	c.Response().Header().Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	return c.JSON(http.StatusOK, response)
}

// sanitizeAndValidateQuery removes comments from a SQL query and validates it is read-only.
// Returns the cleaned query (without comments) and true if the query is safe to execute.
// Returns an empty string and false if the query contains write operations or is invalid.
func sanitizeAndValidateQuery(query string) (string, bool) {
	if query == "" {
		return "", false
	}

	// Normalize and remove comments
	normalizedQuery := strings.TrimSpace(query)
	if normalizedQuery == "" {
		return "", false
	}

	// Remove all comments to get a clean query for both validation and execution
	cleanQuery := removeSQLComments(normalizedQuery)
	cleanQuery = strings.TrimSpace(cleanQuery)

	// If nothing is left after removing comments, reject the query
	if cleanQuery == "" {
		return "", false
	}

	upperQuery := strings.ToUpper(cleanQuery)

	// Define dangerous SQL operations that modify data
	dangerousKeywords := []string{
		"INSERT",
		"UPDATE",
		"DELETE",
		"DROP",
		"ALTER",
		"CREATE",
		"REPLACE",
		"TRUNCATE",
		"GRANT",
		"REVOKE",
	}

	// Check if the clean query starts with any dangerous keyword
	for _, keyword := range dangerousKeywords {
		if strings.HasPrefix(upperQuery, keyword) {
			return "", false
		}
	}

	// Query is valid and read-only, return the cleaned version
	return cleanQuery, true
}

// removeSQLComments removes SQL comments from a string
// Supports both -- single-line comments and /* */ multi-line comments
func removeSQLComments(query string) string {
	var result strings.Builder
	i := 0

	for i < len(query) {
		// Check for single-line comment (-- or #)
		if i+1 < len(query) && (query[i:i+2] == "--" || query[i:i+2] == "/*") {
			if query[i:i+2] == "--" {
				// Skip until the end of line
				for i < len(query) && query[i] != '\n' {
					i++
				}
				if i < len(query) {
					result.WriteByte('\n')
					i++
				}
			} else if query[i:i+2] == "/*" {
				// Skip until closing */
				i += 2
				for i+1 < len(query) {
					if query[i:i+2] == "*/" {
						i += 2
						break
					}
					i++
				}
			}
		} else if i < len(query) {
			result.WriteByte(query[i])
			i++
		}
	}

	return result.String()
}
