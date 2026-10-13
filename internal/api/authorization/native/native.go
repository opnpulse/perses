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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/perses/perses/internal/api/crypto"
	apiInterface "github.com/perses/perses/internal/api/interface"
	"github.com/perses/perses/internal/api/interface/v1/accesstoken"
	"github.com/perses/perses/internal/api/interface/v1/globalrole"
	"github.com/perses/perses/internal/api/interface/v1/globalrolebinding"
	"github.com/perses/perses/internal/api/interface/v1/role"
	"github.com/perses/perses/internal/api/interface/v1/rolebinding"
	"github.com/perses/perses/internal/api/interface/v1/user"
	"github.com/perses/perses/internal/api/utils"
	"github.com/perses/perses/pkg/model/api/config"
	v1 "github.com/perses/perses/pkg/model/api/v1"
	v1Role "github.com/perses/perses/pkg/model/api/v1/role"
	"github.com/sirupsen/logrus"
)

// AceUser represents logged in b3 user in the system
type AceUser struct {
	// the user's id
	ID int64 `json:"id"`
	// the user's username
	UserName string `json:"login"`
	// the user's full name
	FullName string `json:"full_name"`
	// swagger:strfmt email
	Email string `json:"email"`
	// URL to the user's avatar
	AvatarURL string `json:"avatar_url"`
	// User locale
	Language string `json:"language"`
	// Is the user an administrator
	IsAdmin bool `json:"is_admin"`
	// swagger:strfmt date-time
	LastLogin time.Time `json:"last_login,omitempty"`
	// swagger:strfmt date-time
	Created time.Time `json:"created,omitempty"`
	// Is user restricted
	Restricted bool `json:"restricted"`
	// Is user active
	IsActive bool `json:"active"`
	// Is user login prohibited
	ProhibitLogin bool `json:"prohibit_login"`
	// the user's location
	Location string `json:"location"`
	// the user's website
	Website string `json:"website"`
	// the user's description
	Description string `json:"description"`
}

const prodDomain = "appscode.com"

func New(userDAO user.DAO, accessTokenDAO accesstoken.DAO, roleDAO role.DAO, roleBindingDAO rolebinding.DAO,
	globalRoleDAO globalrole.DAO, globalRoleBindingDAO globalrolebinding.DAO, conf config.Config) (*native, error) {
	key, err := hex.DecodeString(string(conf.Security.EncryptionKey))
	if err != nil {
		return nil, err
	}
	n := &native{
		userDAO:              userDAO,
		accessTokenDAO:       accessTokenDAO,
		roleDAO:              roleDAO,
		roleBindingDAO:       roleBindingDAO,
		globalRoleDAO:        globalRoleDAO,
		globalRoleBindingDAO: globalRoleBindingDAO,
		guestPermissions:     conf.Security.Authorization.Provider.Native.GuestPermissions,
		claimMappings:        buildClaimMappings(conf),
		accessKey:            key,
	}
	n.cache.Store(&cache{})
	return n, nil
}

// providerKey uniquely identifies an OAuth/OIDC provider by kind and slug_id.
type providerKey struct {
	kind string
	id   string
}

// claimRoleMapping holds a single resolved mapping from a claim value to a Perses role.
type claimRoleMapping struct {
	claimName  string
	claimValue string
	roleName   string
	// project is empty for GlobalRole mappings; non-empty for project-scoped Role mappings.
	project string
}

// buildClaimMappings indexes all claim→role mappings from the config for fast per-request lookup.
func buildClaimMappings(conf config.Config) map[providerKey][]claimRoleMapping {
	result := make(map[providerKey][]claimRoleMapping)
	for _, p := range conf.Security.Authentication.Providers.OIDC {
		key := providerKey{kind: utils.AuthnKindOIDC, id: p.SlugID}
		for _, cc := range p.Claims {
			for _, m := range cc.Mappings {
				result[key] = append(result[key], claimRoleMapping{
					claimName:  cc.ClaimName,
					claimValue: m.ClaimValue,
					roleName:   m.RoleName,
					project:    m.Project,
				})
			}
		}
	}
	for _, p := range conf.Security.Authentication.Providers.OAuth {
		key := providerKey{kind: utils.AuthnKindOAuth, id: p.SlugID}
		for _, cc := range p.Claims {
			for _, m := range cc.Mappings {
				result[key] = append(result[key], claimRoleMapping{
					claimName:  cc.ClaimName,
					claimValue: m.ClaimValue,
					roleName:   m.RoleName,
					project:    m.Project,
				})
			}
		}
	}
	return result
}

// native is expecting a JWT token to extract the user information and validate its permissions.
type native struct {
	// The key used to sign the JWT token, it is expected to be the same as the one used in the crypto package.
	accessKey []byte
	// cache is an in-memory snapshot of the permissions of all users and of all the roles defined.
	// A snapshot is immutable: it is entirely replaced on every refresh and must never be modified once stored.
	// That way, it can be read concurrently without any lock. Each request must load it only once,
	// so that all its permission checks are done against the same consistent snapshot.
	cache                atomic.Pointer[cache]
	userDAO              user.DAO
	accessTokenDAO       accesstoken.DAO
	roleDAO              role.DAO
	roleBindingDAO       rolebinding.DAO
	globalRoleDAO        globalrole.DAO
	globalRoleBindingDAO globalrolebinding.DAO
	// guestPermissions is shared by all requests and must never be modified.
	guestPermissions []*v1Role.Permission
	// claimMappings maps provider keys to their claim→role mappings, indexed at startup from config.
	claimMappings map[providerKey][]claimRoleMapping
	// refreshSeq is incremented at the start of every refresh, to order them.
	refreshSeq atomic.Uint64
	// publishMutex protects publishedSeq, the sequence number of the refresh that published the current cache.
	publishMutex sync.Mutex
	publishedSeq uint64
}

func (n *native) IsEnabled() bool {
	return true
}

func (n *native) IsNativeAuthz() bool {
	return true
}

// userContext gives access to the values stored in the context of a request, like the user set by the JWT middleware.
// It is implemented by *echo.Context. It allows the tests to control when a request reads its user.
type userContext interface {
	Get(key string) any
}

// toUserContext converts the echo context to a userContext, keeping a nil context nil.
func toUserContext(ctx *echo.Context) userContext {
	if ctx == nil {
		return nil
	}
	return ctx
}

func (n *native) GetUser(ctx *echo.Context) (any, error) {
	return n.getUser(toUserContext(ctx))
}

func (n *native) getUser(ctx userContext) (any, error) {
	// Context can be nil when the function is called outside the request context.
	// For example, the provisioning service is calling every service without any context.
	if ctx == nil {
		return nil, nil // No context provided, cannot retrieve user
	}
	// Verify if it is an anonymous endpoint
	if utils.IsAnonymous(ctx) {
		return nil, nil
	}
	// At this point, we are sure that the context is not nil and the user is not anonymous.
	// The user is expected to be set in the context by the middleware.
	//token, ok := ctx.Get("user").(*jwt.Token) // by default token is stored under `user` key
	//if !ok {
	//	return nil, apiInterface.UnauthorizedError
	//}

	usr, ok := ctx.Get("perses-user").(*v1.User)
	if !ok {
		return nil, apiInterface.UnauthorizedError
	}
	if usr == nil {
		return nil, errors.New("user not found in context")
	}
	return usr, nil
}

func (n *native) GetUsername(ctx *echo.Context) (string, error) {
	return n.getUsername(toUserContext(ctx))
}

func (n *native) getUsername(ctx userContext) (string, error) {
	usr, err := n.getUser(ctx)
	if err != nil {
		return "", err
	}
	if usr == nil {
		return "", nil // No user found in the context, this is an anonymous endpoint
	}
	return usr.(*v1.User).Metadata.Name, nil
}

func (n *native) GetProviderInfo(_ echo.Context) (crypto.ProviderInfo, error) {
	// The native provider here resolves an actual *v1.User from an ACE cookie or access token
	// rather than decoding provider metadata from a JWT, so there is no provider info to report.
	return crypto.ProviderInfo{}, nil
}

func (n *native) GetPublicUser(ctx *echo.Context) (*v1.PublicUser, error) {
	username, err := n.GetUsername(ctx)
	if err != nil {
		return nil, err
	}

	user, err := n.userDAO.Get(username)
	if err != nil {
		return nil, err
	}

	return v1.NewPublicUser(user), nil
}

// Middleware2 attaches AceUser into echo.Context and rejects if not authenticated
func (n *native) Middleware(skipper middleware.Skipper) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if skipper != nil && skipper(c) {
				return next(c)
			}

			// Perses-local tokens are checked first: forwarding them to ACE always fails
			// and makes b3 log "access token does not exist" on every request.
			persesUser, err := loginWithAccessToken(c, n.accessTokenDAO, n.userDAO)
			if err != nil {
				user, aceErr := loginWithAceCookie(c.Request())
				if aceErr != nil || user == nil {
					return c.JSON(http.StatusUnauthorized, map[string]string{
						"error": "unauthorized",
					})
				}
				persesUser, err = n.userDAO.Get(user.UserName)
				if err != nil {
					return c.JSON(http.StatusUnauthorized, map[string]string{
						"error": "unauthorized",
					})
				}
			}
			c.Set("perses-user", persesUser)

			if strings.HasPrefix(persesUser.Metadata.Name, v1.OrgSystemUserPrefix) {
				orgName := strings.TrimPrefix(persesUser.Metadata.Name, v1.OrgSystemUserPrefix)
				persesOrg, err := n.userDAO.Get(orgName)
				if err != nil {
					return c.JSON(http.StatusBadRequest, map[string]string{
						"error": err.Error(),
					})
				}
				c.Set("perses-org", persesOrg)
			}

			if c.Param("owner") != "" {
				owner, err := n.userDAO.Get(c.Param("owner"))
				if err != nil {
					return c.JSON(http.StatusBadRequest, map[string]string{
						"error": err.Error(),
					})
				}

				if persesUser.Metadata.Name != owner.Metadata.Name {
					// checking owners params
					found := false
					orgs, err := n.userDAO.GetAllOrganizationsOfAnUser(persesUser.Metadata.Name)
					if err != nil {
						return c.JSON(http.StatusBadRequest, map[string]string{
							"error": err.Error(),
						})
					}
					for _, org := range orgs {
						if org.Metadata.Name == owner.Metadata.Name {
							found = true
							break
						}
					}
					if !found {
						return c.JSON(http.StatusUnauthorized, map[string]string{
							"error": "unauthorized",
						})
					}
				}
				c.Set("owner", owner)
			}

			return next(c)
		}
	}
}

//func (n *native) Middleware(skipper middleware.Skipper) echo.MiddlewareFunc {
//	jwtMiddlewareConfig := echojwt.Config{
//		Skipper: skipper,
//		BeforeFunc: func(c echo.Context) {
//			// Merge the JWT cookies if they exist to create the token,
//			// and then set the header Authorization with the complete token.
//			payloadCookie, err := c.Cookie(crypto.CookieKeyJWTPayload)
//			if errors.Is(err, http.ErrNoCookie) {
//				logrus.Tracef("cookie %q not found", crypto.CookieKeyJWTPayload)
//				return
//			}
//			signatureCookie, err := c.Cookie(crypto.CookieKeyJWTSignature)
//			if errors.Is(err, http.ErrNoCookie) {
//				logrus.Tracef("cookie %q not found", crypto.CookieKeyJWTSignature)
//				return
//			}
//			c.Request().Header.Set("Authorization", fmt.Sprintf("Bearer %s.%s", payloadCookie.Value, signatureCookie.Value))
//		},
//		NewClaimsFunc: func(_ echo.Context) jwt.Claims {
//			return &jwt.RegisteredClaims{}
//		},
//		SigningMethod: jwt.SigningMethodHS512.Name,
//		SigningKey:    n.accessKey,
//	}
//	return echojwt.WithConfig(jwtMiddlewareConfig)
//}

func loginWithAceCookie(req *http.Request) (*AceUser, error) {
	apiUrl, ok := os.LookupEnv("PLATFORM_APISERVER_DOMAIN")
	if !ok {
		apiUrl = BaseURL(req.Host, false)
	}
	apiUrl = strings.TrimSuffix(apiUrl, "/")

	// Build request to Ace API
	upReq, err := http.NewRequest("GET", fmt.Sprintf("%v/api/v1/user", apiUrl), nil)
	if err != nil {
		return nil, err
	}

	// Copy cookies
	for _, cookie := range req.Cookies() {
		upReq.AddCookie(cookie)
	}

	// Copy headers + CSRF
	upReq.Header = req.Header.Clone()
	if csrf, err := req.Cookie("_csrf"); err == nil {
		upReq.Header.Set("X-Csrf-Token", csrf.Value)
	}

	client := &http.Client{}
	resp, err := client.Do(upReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Ace API returned status %d", resp.StatusCode)
	}

	var user AceUser
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
		return nil, err
	}

	return &user, nil
}

func BaseURL(host string, production bool) string {
	baseDomain := getHost(host)
	if production {
		return fmt.Sprintf("https://%s", baseDomain)
	}
	return fmt.Sprintf("http://%v:3003", baseDomain)
}

func getHost(host string) string {
	addr, _ := SplitHostPortDefault(host, prodDomain, "")
	return addr.Host
}

// projectsWithPermission returns the list of projects for which the given permission map grants
// the requested action+scope. If the wildcard project has permission, it returns immediately
// with [v1.WildcardProject]. Returns nil when no project grants the requested permission.
func projectsWithPermission(projectPermissions map[string][]*v1Role.Permission, requestAction v1Role.Action, requestScope v1Role.Scope) []string {
	if listHasPermission(projectPermissions[v1.WildcardProject], requestAction, requestScope) {
		return []string{v1.WildcardProject}
	}
	var projects []string
	for project, permList := range projectPermissions {
		if project != v1.WildcardProject && listHasPermission(permList, requestAction, requestScope) {
			projects = append(projects, project)
		}
	}
	return projects
}

func (n *native) GetUserProjects(ctx *echo.Context, requestAction v1Role.Action, requestScope v1Role.Scope) ([]string, error) {
	if listHasPermission(n.guestPermissions, requestAction, requestScope) {
		return []string{v1.WildcardProject}, nil
	}

	username, err := n.GetUsername(ctx)
	if err != nil {
		return nil, err
	}
	if username == "" {
		// This method should not be called if the endpoint is anonymous or the username is not found.
		logrus.Error("failed to get username from context to list the user projects")
		return nil, apiInterface.InternalError
	}

	// Claim-based check: if wildcard permission found via claims, short-circuit.
	usr, err := n.GetUser(ctx)
	if err != nil {
		return nil, err
	}
	c := n.cache.Load()
	if claims, ok := usr.(*crypto.JWTClaims); ok {
		if claimProjects := projectsWithPermission(n.claimPermissions(c, claims), requestAction, requestScope); len(claimProjects) > 0 {
			return claimProjects, nil
		}
	}
	return projectsWithPermission(c.permissions[username], requestAction, requestScope), nil
}

func (n *native) HasPermission(ctx *echo.Context, requestAction v1Role.Action, requestProject string, requestScope v1Role.Scope) bool {
	// If the context is nil, it means the function is called internally without a request context.
	// And in this case, we assume we want to bypass the authorization check.
	if ctx == nil {
		return true
	}
	if utils.IsAnonymous(ctx) {
		// If the endpoint is anonymous, we allow the request to pass through.
		return true
	}
	username, err := n.GetUsername(ctx)
	if err != nil {
		logrus.WithError(err).Error("failed to get username from context to check the user permissions")
		return false // If we cannot get the username, we cannot check the permissions
	}
	if username == "" {
		// At this point, as the endpoint is not anonymous, we should have a username in the context.
		// If we don't, it means something went wrong, and we cannot check the permissions.
		logrus.Error("no username found in the context, this should not happen in a native RBAC implementation")
		return false // No username found, cannot check permissions
	}
	// Checking default permissions
	if ok := listHasPermission(n.guestPermissions, requestAction, requestScope); ok {
		return true
	}
	// Claim-based check (stateless, from JWT)
	usr, err := n.GetUser(ctx)
	if err != nil {
		logrus.WithError(err).Error("unable to retrieve user from context")
		return false
	}
	c := n.cache.Load()
	if claims, ok := usr.(*crypto.JWTClaims); ok {
		claimPerms := n.claimPermissions(c, claims)
		if listHasPermission(claimPerms[v1.WildcardProject], requestAction, requestScope) {
			return true
		}
		if requestProject != v1.WildcardProject && listHasPermission(claimPerms[requestProject], requestAction, requestScope) {
			return true
		}
	}
	// Checking cached permissions
	return c.hasPermission(username, requestAction, requestProject, requestScope)
}

// For native auth, creating a project requires a global permission.
func (n *native) HasCreateProjectPermission(ctx *echo.Context, projectName string) bool {
	return n.HasPermission(ctx, v1Role.CreateAction, v1.WildcardProject, v1Role.ProjectScope)
}

func (n *native) GetPermissions(ctx *echo.Context) (map[string][]*v1Role.Permission, error) {
	return n.getPermissions(toUserContext(ctx))
}

func (n *native) getPermissions(ctx userContext) (map[string][]*v1Role.Permission, error) {
	username, err := n.getUsername(ctx)
	if err != nil {
		return nil, err
	}
	if username == "" {
		// This use case should not happen.
		logrus.Error("No username found in the context, this should not happen in a native RBAC implementation")
		return nil, apiInterface.InternalError
	}
	usr, err := n.getUser(ctx)
	if err != nil {
		return nil, err
	}
	c := n.cache.Load()
	userPermissions := make(map[string][]*v1Role.Permission)
	// The guest permissions are shared by all requests: they must be cloned,
	// otherwise the appends below could write into their backing array.
	userPermissions[v1.WildcardProject] = slices.Clone(n.guestPermissions)
	for project, projectPermissions := range c.permissions[username] {
		userPermissions[project] = append(userPermissions[project], projectPermissions...)
	}
	// Merge claim-based permissions
	if claims, ok := usr.(*crypto.JWTClaims); ok {
		for project, perms := range n.claimPermissions(c, claims) {
			userPermissions[project] = append(userPermissions[project], perms...)
		}
	}
	return userPermissions, nil
}

// RefreshPermissionsAndRoles rebuilds the permission cache from the database and publishes it.
// It is called synchronously by the API handlers (first login of an OAuth/OIDC user, any change on a RBAC resource, ...),
// so the refreshes are not serialized: a refresh doesn't have to wait for the other ones in progress.
// Instead, each refresh gets a sequence number when it starts, and its result is only published if no refresh
// that started later has already been published. Otherwise, a slow refresh that read the database before a change
// could overwrite the cache built by a more recent refresh that includes this change.
func (n *native) RefreshPermissionsAndRoles() error {
	seq := n.refreshSeq.Add(1)
	permissions, globalRoles, roles, err := n.loadAllPermissionsAndRoles()
	if err != nil {
		return err
	}
	n.publishMutex.Lock()
	defer n.publishMutex.Unlock()
	if seq < n.publishedSeq {
		// A more recent cache has already been published.
		return nil
	}
	n.publishedSeq = seq
	// Publish a brand-new snapshot: the requests in progress keep using the previous one.
	n.cache.Store(&cache{
		permissions: permissions,
		globalRoles: globalRoles,
		roles:       roles,
	})
	return nil
}

// loadAllPermissionsAndRoles is loading all permissions for all users.
func (n *native) loadAllPermissionsAndRoles() (usersPermissions, []*v1.GlobalRole, []*v1.Role, error) {
	users, err := n.userDAO.List(&user.Query{})
	if err != nil {
		return nil, nil, nil, err
	}
	roles, err := n.roleDAO.List(&role.Query{})
	if err != nil {
		return nil, nil, nil, err
	}
	globalRoles, err := n.globalRoleDAO.List(&globalrole.Query{})
	if err != nil {
		return nil, nil, nil, err
	}
	roleBindings, err := n.roleBindingDAO.List(&rolebinding.Query{})
	if err != nil {
		return nil, nil, nil, err
	}
	globalRoleBindings, err := n.globalRoleBindingDAO.List(&globalrolebinding.Query{})
	if err != nil {
		return nil, nil, nil, err
	}
	return buildUsersPermissions(users, globalRoles, roles, globalRoleBindings, roleBindings), globalRoles, roles, nil
}

// claimPermissions resolves the permissions granted by a user's PersistedClaims based on
// the provider's claim→role mappings defined in the config, and on the roles of the given cache snapshot.
// Returns a map of project → permissions (using v1.WildcardProject for GlobalRole mappings).
// Returns nil when no matching mappings are found.
func (n *native) claimPermissions(c *cache, claims *crypto.JWTClaims) map[string][]*v1Role.Permission {
	if claims == nil || len(claims.PersistedClaims) == 0 {
		return nil
	}
	key := providerKey{kind: claims.ProviderKind, id: claims.ProviderID}
	mappings, ok := n.claimMappings[key]
	if !ok {
		return nil
	}

	result := make(map[string][]*v1Role.Permission)
	for _, m := range mappings {
		claimValues := claims.PersistedClaims[m.claimName]
		if !slices.Contains(claimValues, m.claimValue) {
			continue
		}
		if m.project == "" {
			// GlobalRole mapping
			grole := findGlobalRole(c.globalRoles, m.roleName)
			if grole == nil {
				logrus.Warningf("claim mapping references unknown GlobalRole %q", m.roleName)
				continue
			}
			for i := range grole.Spec.Permissions {
				result[v1.WildcardProject] = append(result[v1.WildcardProject], &grole.Spec.Permissions[i])
			}
		} else {
			// Project-scoped Role mapping
			prole := findRole(c.roles, m.project, m.roleName)
			if prole == nil {
				logrus.Warningf("claim mapping references unknown Role %q in project %q", m.roleName, m.project)
				continue
			}
			for i := range prole.Spec.Permissions {
				result[m.project] = append(result[m.project], &prole.Spec.Permissions[i])
			}
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func loginWithAccessToken(ctx echo.Context, accessTokenDAO accesstoken.DAO, userDAO user.DAO) (*v1.User, error) {
	// Read only the URL query: ParseForm would drain urlencoded POST bodies (e.g. Prometheus query_range),
	// and the datasource proxy would then forward the original Content-Length with an empty body.
	tokenSHA := ctx.QueryParam("token")
	if len(tokenSHA) == 0 {
		tokenSHA = ctx.QueryParam("access_token")
	}
	if len(tokenSHA) == 0 {
		// Well, check with header again.
		auHead := ctx.Request().Header.Get("Authorization")
		if len(auHead) > 0 {
			auths := strings.Fields(auHead)
			if len(auths) == 2 && (auths[0] == "token" || strings.ToLower(auths[0]) == "bearer") {
				tokenSHA = auths[1]
			}
		}
	}

	if len(tokenSHA) > 0 {
		if strings.Contains(tokenSHA, ".") {
			return nil, apiInterface.UnauthorizedError
		}

		t, err := accessTokenDAO.Get(tokenSHA)
		if err != nil {
			return nil, err
		}

		fmt.Printf("loginWithAccessToken: %+v\n", t)

		user, err := userDAO.GetByID(t.UID)
		if err != nil {
			return nil, err
		}

		fmt.Printf("user: %+v\n", user)

		return user, nil
	}
	return nil, apiInterface.UnauthorizedError
}
