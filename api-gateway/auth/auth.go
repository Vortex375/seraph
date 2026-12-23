// Copyright © 2024 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option)
// any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/spf13/viper"
	cachecontrol "go.eigsys.de/gin-cachecontrol/v2"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"golang.org/x/crypto/bcrypt"

	"github.com/google/uuid"
	"go.uber.org/fx"
	"golang.org/x/oauth2"
	"umbasa.net/seraph/api-gateway/gateway-handler"
	"umbasa.net/seraph/logging"

	"github.com/zitadel/oidc/v3/pkg/client/rs"
	zoidc "github.com/zitadel/oidc/v3/pkg/oidc"
)

var Module = fx.Module("auth",
	fx.Provide(
		New,
		// The Subsonic API key store (contracts/rest-api.md) over the gateway
		// auth database; *mongo.Database comes from mongodb.Module.
		NewApiKeyStore,
	),
)

type Params struct {
	fx.In

	Log   *logging.Logger
	Viper *viper.Viper
	Js    jetstream.JetStream

	Db  *mongo.Database
	Mig Migrations
}

type Result struct {
	fx.Out

	Auth    Auth
	Handler gateway.GatewayHandler `group:"gatewayhandlers"`
}

type Auth interface {
	AuthMiddleware(enablePasswordAuth bool, realm string) func(*gin.Context) bool
	GetUserId(context.Context) string
	IsSpaceAdmin(context.Context) bool
}

type oidcAuth struct {
	log            *slog.Logger
	configUrl      string
	resourceServer rs.ResourceServer
	config         *oauth2.Config
	offlineConfig  *oauth2.Config
	verifier       *oidc.IDTokenVerifier

	appClientId    string
	allowedClients []string
	// warnNoClient logs once that introspection returned neither client_id nor aud
	warnNoClient sync.Once

	// passwordCacheKey is random per process: HMAC keys for the password cache.
	// Instances therefore do not share password cache entries, which is fine (they re-authenticate).
	passwordCacheKey []byte
	passwordCache    jetstream.KeyValue
	// introspection cache is keyed by hex(SHA-256(access token)), never by the token itself
	introspectionCache jetstream.KeyValue

	tokenStore TokenStore

	spaceAdminClaimKey string
}

// passwordCacheEntry is the value of a password cache entry. The entry is only used while
// Expires is in the future and PasswordHash still matches the token store (see getTokenFromPasswordCache).
type passwordCacheEntry struct {
	Token        *oauth2.Token `json:"token"`
	PasswordHash string        `json:"passwordHash"`
	Expires      time.Time     `json:"expires"`
}

const passwordCacheTTL = 5 * time.Minute

type userIdKey struct{}
type introspectionClaimsKey struct{}

func New(p Params) (Result, error) {
	log := p.Log.GetLogger("auth")

	p.Viper.SetDefault("auth.enabled", true)
	p.Viper.SetDefault("auth.configURL", "http://localhost:8081/realms/seraph")
	p.Viper.SetDefault("auth.redirectURL", "http://localhost:8080/auth/callback")
	p.Viper.SetDefault("auth.clientId", "seraph")
	p.Viper.SetDefault("auth.appClientId", "seraph-app")
	p.Viper.SetDefault("auth.clientScopes", make([]string, 0))
	p.Viper.SetDefault("auth.allowedClients", make([]string, 0))

	if !p.Viper.GetBool("auth.enabled") {
		log.Warn("AUTHENTICATION DISABLED via auth.enabled parameter!! Access to all APIs and data is granted without login.")
		auth := &noAuth{}
		return Result{Auth: auth, Handler: auth}, nil
	}

	configURL := p.Viper.GetString("auth.configURL")
	clientID := p.Viper.GetString("auth.clientId")
	clientSecret := p.Viper.GetString("auth.clientSecret")
	clientScopes := p.Viper.GetStringSlice("auth.clientScopes")
	redirectURL := p.Viper.GetString("auth.redirectURL")
	appClientId := p.Viper.GetString("auth.appClientId")
	allowedClients := p.Viper.GetStringSlice("auth.allowedClients")
	ctx := context.Background()

	log.Info("oidc configuration", "issuer", configURL, "clientId", clientID, "clientScopes", clientScopes, "redirectUrl", redirectURL)

	provider, err := oidc.NewProvider(ctx, configURL)
	if err != nil {
		return Result{}, err
	}

	resourceServer, err := rs.NewResourceServerClientCredentials(ctx, configURL, clientID, clientSecret)
	if err != nil {
		return Result{}, err
	}

	scopes := append(append(make([]string, 0, 3+len(clientScopes)), oidc.ScopeOpenID, "profile", "email"), clientScopes...)

	oauth2Config := oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		// Discovery returns the OAuth2 endpoints.
		Endpoint: provider.Endpoint(),
		// "openid" is a required scope for OpenID Connect flows.
		Scopes: scopes,
	}

	verifier := provider.Verifier(&oidc.Config{
		ClientID: clientID,
	})

	offlineConfig := oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		// Discovery returns the OAuth2 endpoints.
		Endpoint: provider.Endpoint(),
		// "openid" is a required scope for OpenID Connect flows.
		Scopes: append(append(make([]string, 0, len(scopes)+1), scopes...), oidc.ScopeOfflineAccess),
	}

	cacheKey := make([]byte, 32)
	if _, err := rand.Read(cacheKey); err != nil {
		return Result{}, err
	}

	passwordCache, err := p.Js.CreateOrUpdateKeyValue(context.Background(), jetstream.KeyValueConfig{
		Bucket: "SERAPH_AUTH_PASSWORD",
		TTL:    passwordCacheTTL,
	})
	if err != nil {
		return Result{}, err
	}

	introspectionCache, err := p.Js.CreateOrUpdateKeyValue(context.Background(), jetstream.KeyValueConfig{
		Bucket: "SERAPH_AUTH_INTROSPECTION",
		TTL:    passwordCacheTTL,
	})
	if err != nil {
		return Result{}, err
	}

	p.Viper.SetDefault("auth.spaceAdminClaimKey", "roles")
	spaceAdminClaimKey := p.Viper.GetString("auth.spaceAdminClaimKey")

	auth := &oidcAuth{
		log:                log,
		configUrl:          configURL,
		resourceServer:     resourceServer,
		config:             &oauth2Config,
		offlineConfig:      &offlineConfig,
		verifier:           verifier,
		passwordCacheKey:   cacheKey,
		passwordCache:      passwordCache,
		introspectionCache: introspectionCache,
		tokenStore:         NewTokenStore(p.Db),
		appClientId:        appClientId,
		allowedClients:     allowedClients,
		spaceAdminClaimKey: spaceAdminClaimKey,
	}

	return Result{Auth: auth, Handler: auth}, nil
}

func (a *oidcAuth) Setup(app *gin.Engine, apiGroup *gin.RouterGroup, publicApiGroup *gin.RouterGroup) {
	authGroup := app.Group("/auth", cachecontrol.New(cachecontrol.NoCachePreset))
	authGroup.GET("/config", func(ctx *gin.Context) {
		resp := struct {
			Issuer      string
			AppClientId string
		}{
			Issuer:      a.configUrl,
			AppClientId: a.appClientId,
		}

		ctx.JSON(http.StatusOK, resp)
	})
	authGroup.GET("/callback", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)
		defer sess.Save()

		redirectTo, hasRedirect := sess.Get("auth_callback_redirect").(string)
		password, isRegisterPassword := sess.Get("auth_register_password").(string)
		state, ok := sess.Get("auth_state").(string)

		if !ok || state == "" {
			ctx.AbortWithError(http.StatusInternalServerError, errors.New("auth: missing state"))
			return
		}
		sess.Delete("auth_state")

		if ctx.Query("state") != state {
			ctx.AbortWithError(http.StatusBadRequest, errors.New("auth: state did not match"))
			return
		}

		oauth2Token, err := a.config.Exchange(ctx.Request.Context(), ctx.Query("code"))
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, fmt.Errorf("auth: failed to exchange token: %w", err))
			return
		}

		rawIDToken, ok := oauth2Token.Extra("id_token").(string)
		if !ok {
			ctx.AbortWithError(http.StatusInternalServerError, errors.New("auth: no id_token field in oauth2 token"))
			return
		}

		idToken, err := a.verifier.Verify(ctx.Request.Context(), rawIDToken)
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, fmt.Errorf("auth: failed to verify ID Token: %w", err))
			return
		}

		if isRegisterPassword && password != "" {
			sess.Delete("auth_register_password")
			claims := struct {
				Username string `json:"preferred_username"`
			}{}
			idToken.Claims(&claims)
			// without a username or refresh token the app password could never be used
			if claims.Username == "" || oauth2Token.RefreshToken == "" {
				ctx.AbortWithError(http.StatusInternalServerError, errors.New("auth: refusing to register app password: missing preferred_username or refresh token"))
				return
			}
			a.log.Info("Registering new auth password", "username", claims.Username)
			err = a.tokenStore.registerTokenWithPassword(ctx, idToken.Subject, claims.Username, password, oauth2Token.RefreshToken)
			if err != nil {
				ctx.AbortWithError(http.StatusInternalServerError, fmt.Errorf("auth: failed to register app password: %w", err))
				return
			}
		} else {
			setUserId(ctx, idToken.Subject)
			storeTokenToSession(sess, oauth2Token)
			sess.Save()
		}

		if hasRedirect {
			sess.Delete("auth_callback_redirect")
			if redirectTo != "" {
				ctx.Redirect(http.StatusFound, redirectTo)
				ctx.Abort()
			}
		}
	})

	authGroup.GET("/password", func(ctx *gin.Context) {
		nonce := uuid.NewString()
		resp := struct {
			Nonce string `json:"nonce"`
		}{nonce}

		data, err := json.Marshal(resp)
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		sess := sessions.Default(ctx)
		sess.Set("auth_register_password_nonce", nonce)
		sess.Save()

		ctx.Data(http.StatusOK, gin.MIMEJSON, data)
	})

	authGroup.POST("/password", func(ctx *gin.Context) {
		body := struct {
			Nonce    string `json:"nonce" form:"nonce" binding:"required"`
			Password string `json:"password" form:"password" binding:"required"`
		}{}
		err := ctx.ShouldBind(&body)

		if err != nil {
			ctx.AbortWithError(http.StatusBadRequest, err)
			return
		}

		sess := sessions.Default(ctx)

		// the nonce is single-use: consume it (persisted) whether or not it matches
		nonce, _ := sess.Get("auth_register_password_nonce").(string)
		sess.Delete("auth_register_password_nonce")
		sess.Save()
		if nonce == "" || nonce != body.Nonce {
			ctx.AbortWithError(http.StatusBadRequest, errors.New("invalid nonce"))
			return
		}

		state := uuid.New().String()
		sess.Set("auth_state", state)
		sess.Set("auth_register_password", body.Password)
		sess.Save()
		ctx.Redirect(http.StatusFound, a.offlineConfig.AuthCodeURL(state))
	})

	authGroup.DELETE("/password", func(ctx *gin.Context) {
		// no middleware runs on /auth, so authenticate here (session or Bearer)
		if !a.AuthMiddleware(false, "")(ctx) {
			return
		}
		userId := a.GetUserId(ctx.Request.Context())
		if userId == "" {
			ctx.AbortWithStatus(http.StatusForbidden)
			return
		}

		sess := sessions.Default(ctx)
		nonce, _ := sess.Get("auth_register_password_nonce").(string)
		sess.Delete("auth_register_password_nonce")
		sess.Save()
		queryNonce := ctx.Query("nonce")
		if nonce == "" || nonce != queryNonce {
			ctx.AbortWithError(http.StatusBadRequest, errors.New("invalid nonce"))
			return
		}

		err := a.tokenStore.deleteToken(ctx, userId)
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		ctx.Status(http.StatusNoContent)
	})

	// check login status for current session or trigger redirect
	authGroup.GET("/login", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)

		var redirect bool = false
		redirectParam := ctx.Query("redirect")
		if redirectParam != "" {
			var err error
			redirect, err = strconv.ParseBool(redirectParam)
			if err != nil {
				redirect = false
			}
		}

		token, _ := a.getTokenFromSession(sess)
		if token == nil {
			if redirect {
				a.sendRedirect(ctx)
			} else {
				ctx.AbortWithStatus(http.StatusForbidden)
			}
			return
		}

		//attempt token refresh
		token, err := a.config.TokenSource(ctx, token).Token()
		if err != nil {
			// token failed to refresh
			// remove the stored token from the session
			sess.Delete("auth_token")
			sess.Save()

			if redirect {
				a.sendRedirect(ctx)
			} else {
				ctx.AbortWithStatus(http.StatusForbidden)
			}
			return
		}

		// store the (possibly rotated) token back to the session
		storeTokenToSession(sess, token)
		sess.Save()

		toParam := ctx.Query("to")
		if toParam != "" {
			ctx.Redirect(http.StatusFound, a.safeRedirect(ctx.Request, toParam))
			return
		}

		// the tokens are never sent to the client: the session cookie is HttpOnly
		ctx.JSON(http.StatusOK, struct{}{})
	})
}

// safeRedirect returns to unless it is a redirect target this server may send the user to:
// a relative path starting with "/" (not "//" or "/\"), or an http(s) URL without userinfo
// whose host is the request's host or the host of the configured redirect URL. Anything else returns "/".
func (a *oidcAuth) safeRedirect(req *http.Request, to string) string {
	for _, r := range to {
		if unicode.IsControl(r) || r == '\\' {
			return "/"
		}
	}

	if strings.HasPrefix(to, "/") {
		if strings.HasPrefix(to, "//") {
			return "/"
		}
		return to
	}

	u, err := url.Parse(to)
	if err != nil || !u.IsAbs() {
		return "/"
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Host == "" {
		return "/"
	}

	if strings.EqualFold(u.Host, req.Host) {
		return to
	}
	if redirect, err := url.Parse(a.config.RedirectURL); err == nil && redirect.Host != "" && strings.EqualFold(u.Host, redirect.Host) {
		return to
	}
	return "/"
}

func (a *oidcAuth) AuthMiddleware(passwordAuth bool, realm string) func(*gin.Context) bool {
	return func(ctx *gin.Context) bool {
		var sess sessions.Session
		var token *oauth2.Token
		var err error
		var bearerAuth bool
		// set when the token was read from the password cache
		var cached *passwordCacheEntry

		// if Authorization header is present, use it
		authHeader := ctx.GetHeader("Authorization")
		if authHeader != "" {
			// first, check for Authorization: Bearer
			token, err = a.getBearerToken(ctx)
			if err != nil {
				if !passwordAuth {
					ctx.AbortWithError(http.StatusBadRequest, err)
					return false
				}
				// malformed Authorization header on a route that accepts passwords: ask for credentials
				a.authenticationFailed(ctx, false, passwordAuth, realm)
				return false
			}

			if token != nil {
				bearerAuth = true
			}

			// when passwordAuth is enabled, check for Authorization: Basic
			if token == nil && passwordAuth {
				// re-use password authentication from cache
				cached, err = a.getTokenFromPasswordCache(ctx)
				if err != nil {
					ctx.AbortWithError(http.StatusInternalServerError, err)
					return false
				}
				if cached != nil {
					token = cached.Token
				}

				// retrieve token from token store
				var hasStored bool
				if token == nil {
					token, hasStored, err = a.getTokenFromTokenStore(ctx)
					if err != nil {
						ctx.AbortWithError(http.StatusInternalServerError, err)
						return false
					}
				}

				// use direct access grant
				if token == nil && !hasStored {
					token, err = a.getTokenWithPassword(ctx)
					if err != nil {
						if authErr, ok := err.(*oauth2.RetrieveError); ok && authErr.ErrorCode != "" {
							// status code returned from Authentication server -> likely invalid credentials
							a.log.Error("unable to authenticate with password", "error", err)
							token = nil
						} else {
							// internal or unknown error
							ctx.AbortWithError(http.StatusInternalServerError, err)
							return false
						}
					}
				}
			}
		} else {
			// otherwise, get token from session
			sess = sessions.Default(ctx)
			token, err = a.getTokenFromSession(sess)
			if err != nil {
				ctx.AbortWithError(http.StatusInternalServerError, err)
				return false
			}
		}

		// no Authorization header and no session
		if token == nil {
			a.authenticationFailed(ctx, bearerAuth, passwordAuth, realm)
			return false
		}

		// attempt token refresh
		token, err = a.config.TokenSource(ctx.Request.Context(), token).Token()
		if err != nil {
			// token failed to refresh
			if sess != nil {
				// remove the stored token from the session
				sess.Delete("auth_token")
				sess.Save()
			}

			a.authenticationFailed(ctx, bearerAuth, passwordAuth, realm)
			return false
		}

		introspection, err := a.introspectToken(ctx, token)
		if err != nil {
			ctx.AbortWithError(http.StatusServiceUnavailable, err)
			return false
		}

		if !a.verifyToken(introspection) {
			a.authenticationFailed(ctx, bearerAuth, passwordAuth, realm)
			return false
		}

		// user authenticated
		setUserId(ctx, introspection.Subject)

		// store introspection claims for role checks
		if introspection.Claims != nil {
			ctx.Request = ctx.Request.WithContext(
				context.WithValue(ctx.Request.Context(), introspectionClaimsKey{}, introspection.Claims),
			)
		}

		if sess != nil {
			// if no Authorization header was used, token is stored to session
			storeTokenToSession(sess, token)
			sess.Save()
		} else if passwordAuth && !bearerAuth {
			// if Authorization: Basic was used, the token obtained via password is cached
			// (bearer token is never cached)
			if err := a.addTokenToPasswordCache(ctx, cached, token); err != nil {
				a.log.Error("error putting token to password cache", "error", err)
			}
		}

		return true
	}
}

func (a *oidcAuth) authenticationFailed(ctx *gin.Context, bearerAuth, passwordAuth bool, realm string) {
	if bearerAuth {
		// no redirect is sent when client provided Bearer token
		ctx.AbortWithStatus(http.StatusForbidden)
	} else if passwordAuth {
		a.deleteTokenFromPasswordCache(ctx)
		// respond with HTTP 401 and WWW-Authenticate header to initiate password authentication (for WebDAV)
		a.sendPasswordAuth(ctx, realm)
	} else {
		// redirect to login
		a.sendRedirect(ctx)
		ctx.Abort()
	}
}

func (a *oidcAuth) sendRedirect(ctx *gin.Context) {
	sess := sessions.Default(ctx)

	state := uuid.New().String()
	sess.Set("auth_state", state)
	// the redirect target is kept in the session; an overlong one is not stored (the callback then does not redirect)
	if redirect := ctx.Request.URL.String(); len(redirect) <= 2048 {
		sess.Set("auth_callback_redirect", redirect)
	} else {
		sess.Delete("auth_callback_redirect")
	}
	sess.Save()
	ctx.Redirect(http.StatusFound, a.config.AuthCodeURL(state))
}

func (a *oidcAuth) sendPasswordAuth(ctx *gin.Context, realm string) {
	ctx.Header("WWW-Authenticate", fmt.Sprintf("Basic realm=\"%s\"", realm))
	ctx.AbortWithStatus(http.StatusUnauthorized)
}

func (a *oidcAuth) GetUserId(ctx context.Context) string {
	if v, ok := ctx.Value(userIdKey{}).(string); ok {
		return v
	}
	return ""
}

func setUserId(ctx *gin.Context, subject string) {
	ctx.Request = ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), userIdKey{}, subject))
}

func (a *oidcAuth) getBearerToken(ctx *gin.Context) (*oauth2.Token, error) {
	authHeader := ctx.GetHeader("Authorization")
	if authHeader != "" {
		parts := strings.Split(authHeader, " ")
		if len(parts) != 2 {
			return nil, errors.New("auth: invalid Authorization header")
		}
		if !strings.EqualFold("Bearer", parts[0]) {
			return nil, nil
		}
		return &oauth2.Token{
			AccessToken: parts[1],
		}, nil
	}
	return nil, nil
}

// passwordCacheKeyFor returns the NATS KV key for Basic credentials. It is an HMAC keyed with
// a per-process random key, so neither the password nor a reusable hash of it is stored in NATS.
func (a *oidcAuth) passwordCacheKeyFor(username, password string) string {
	mac := hmac.New(sha256.New, a.passwordCacheKey)
	mac.Write([]byte(username + ":" + password))
	return hex.EncodeToString(mac.Sum(nil))
}

// getTokenFromPasswordCache returns the cached entry for the Basic credentials, or nil on a miss.
// An entry is a miss when it expired or when the app password stored for the user changed since it was cached.
func (a *oidcAuth) getTokenFromPasswordCache(ctx *gin.Context) (*passwordCacheEntry, error) {
	username, password, ok := ctx.Request.BasicAuth()
	if !ok {
		return nil, nil
	}
	key := a.passwordCacheKeyFor(username, password)

	kv, err := a.passwordCache.Get(ctx, key)
	if err != nil {
		if errors.Is(err, jetstream.ErrKeyNotFound) || errors.Is(err, jetstream.ErrKeyDeleted) {
			return nil, nil
		}
		return nil, err
	}

	entry := passwordCacheEntry{}
	if err := json.Unmarshal(kv.Value(), &entry); err != nil || entry.Token == nil {
		a.log.Error("error retrieving token from password cache", "error", err)
		a.passwordCache.Delete(ctx, key)
		return nil, nil
	}

	if time.Now().After(entry.Expires) {
		a.passwordCache.Delete(ctx, key)
		return nil, nil
	}

	// revoked or changed app passwords must stop working at once, on every instance
	currentHash, err := a.tokenStore.getPasswordHash(ctx, username)
	if err != nil {
		return nil, err
	}
	if currentHash != entry.PasswordHash {
		a.passwordCache.Delete(ctx, key)
		return nil, nil
	}

	return &entry, nil
}

func (a *oidcAuth) deleteTokenFromPasswordCache(ctx *gin.Context) error {
	username, password, ok := ctx.Request.BasicAuth()
	if !ok {
		return nil
	}
	return a.passwordCache.Delete(ctx, a.passwordCacheKeyFor(username, password))
}

// addTokenToPasswordCache caches token for the Basic credentials of the request.
// cached is the entry the token was read from, or nil if the token was obtained from the token store or directly.
// An unchanged cached token is not written again, so its expiry is never extended.
func (a *oidcAuth) addTokenToPasswordCache(ctx *gin.Context, cached *passwordCacheEntry, token *oauth2.Token) error {
	username, password, ok := ctx.Request.BasicAuth()
	if !ok {
		return nil
	}

	if cached != nil && cached.Token.AccessToken == token.AccessToken && cached.Token.RefreshToken == token.RefreshToken {
		return nil
	}

	passwordHash, err := a.tokenStore.getPasswordHash(ctx, username)
	if err != nil {
		return err
	}
	// the stored app password changed in the meantime: do not cache a token for the old credentials
	if passwordHash != "" && bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)) != nil {
		return nil
	}

	expires := time.Now().Add(passwordCacheTTL)
	if cached != nil {
		expires = cached.Expires
	}

	data, err := json.Marshal(passwordCacheEntry{Token: token, PasswordHash: passwordHash, Expires: expires})
	if err != nil {
		return err
	}

	_, err = a.passwordCache.Put(ctx, a.passwordCacheKeyFor(username, password), data)
	return err
}

func (a *oidcAuth) getTokenFromTokenStore(ctx *gin.Context) (*oauth2.Token, bool, error) {
	if username, password, ok := ctx.Request.BasicAuth(); ok {
		refreshToken, has, err := a.tokenStore.getTokenWithPassword(ctx, username, password)
		if err != nil {
			return nil, has, err
		}
		if refreshToken == "" {
			return nil, has, nil
		}
		return &oauth2.Token{
			RefreshToken: refreshToken,
		}, has, nil
	}
	return nil, false, nil
}

func (a *oidcAuth) getTokenWithPassword(ctx *gin.Context) (*oauth2.Token, error) {
	if username, password, ok := ctx.Request.BasicAuth(); ok {
		return a.config.PasswordCredentialsToken(ctx, username, password)
	}
	return nil, nil
}

func storeTokenToSession(sess sessions.Session, token *oauth2.Token) error {
	v, err := json.Marshal(token)
	if err != nil {
		return err
	}
	sess.Set("auth_token", string(v))

	return nil
}

func (a *oidcAuth) getTokenFromSession(sess sessions.Session) (*oauth2.Token, error) {
	jsonToken, _ := sess.Get("auth_token").(string)

	if jsonToken == "" {
		return nil, nil
	}

	token := oauth2.Token{}

	err := json.Unmarshal([]byte(jsonToken), &token)
	if err != nil {
		a.log.Error("error retrieving token from session", "error", err)
		sess.Delete("auth_token")
		return nil, err
	}
	return &token, nil
}

// introspectionCacheKey keys the introspection cache by a hash of the access token, never by the token itself
func introspectionCacheKey(accessToken string) string {
	sum := sha256.Sum256([]byte(accessToken))
	return hex.EncodeToString(sum[:])
}

func (a *oidcAuth) introspectToken(ctx *gin.Context, token *oauth2.Token) (*zoidc.IntrospectionResponse, error) {
	cacheKey := introspectionCacheKey(token.AccessToken)
	kv, err := a.introspectionCache.Get(ctx.Request.Context(), cacheKey)
	if err != nil {
		if !errors.Is(err, jetstream.ErrKeyNotFound) && !errors.Is(err, jetstream.ErrKeyDeleted) {
			a.log.Error("error retrieving token introspection from cache", "error", err)
		}
		kv = nil
	}

	if kv != nil {
		resp := zoidc.IntrospectionResponse{}
		err = json.Unmarshal(kv.Value(), &resp)
		if err != nil {
			a.log.Error("error retrieving token introspection from cache", "error", err)
			a.introspectionCache.Delete(ctx.Request.Context(), cacheKey)
		} else {
			return &resp, nil
		}
	}

	resp, err := rs.Introspect[*zoidc.IntrospectionResponse](ctx.Request.Context(), a.resourceServer, token.AccessToken)
	if err != nil {
		return nil, err
	}

	data, err := json.Marshal(resp)
	if err != nil {
		a.log.Error("error putting introspection value to cache", "error", err)
		return nil, err
	}
	_, err = a.introspectionCache.Put(ctx.Request.Context(), cacheKey, data)
	if err != nil {
		a.log.Error("error putting introspection value to cache", "error", err)
		return nil, err
	}
	return resp, nil
}

func (a *oidcAuth) verifyToken(introspection *zoidc.IntrospectionResponse) bool {
	// check token is active
	if !introspection.Active {
		return false
	}

	// check token is not expired (required when using token from cache)
	if time.Now().UTC().After(introspection.Expiration.AsTime()) {
		return false
	}

	// check issuer matches
	if !(a.configUrl == introspection.Issuer) {
		return false
	}

	// check all requested scopes are present
	for _, scope := range a.config.Scopes {
		if !slices.Contains(introspection.Scope, scope) {
			return false
		}
	}

	// check the token was issued to a client this server accepts
	return a.clientAllowed(introspection)
}

// clientAllowed accepts tokens issued to the configured client, the app client, a client in
// auth.allowedClients, or whose audience contains the configured client. client_id and aud are
// both optional in token introspection (RFC 7662): when neither is returned the check cannot be made.
func (a *oidcAuth) clientAllowed(introspection *zoidc.IntrospectionResponse) bool {
	if introspection.ClientID == "" && len(introspection.Audience) == 0 {
		a.warnNoClient.Do(func() {
			a.log.Warn("token introspection returned neither client_id nor aud: accepting tokens without a client check")
		})
		return true
	}

	if introspection.ClientID != "" &&
		(introspection.ClientID == a.config.ClientID || introspection.ClientID == a.appClientId || slices.Contains(a.allowedClients, introspection.ClientID)) {
		return true
	}

	if slices.Contains(introspection.Audience, a.config.ClientID) {
		return true
	}

	a.log.Warn("rejecting token issued to a client that is not allowed; add it to auth.allowedClients to accept it", "clientId", introspection.ClientID)
	return false
}

func (a *oidcAuth) IsSpaceAdmin(ctx context.Context) bool {
	// the middleware stores claims on the request context; a *gin.Context
	// only falls through to it with engine.ContextWithFallback, which the
	// gateway does not set
	if gc, ok := ctx.(*gin.Context); ok && gc.Request != nil {
		ctx = gc.Request.Context()
	}
	claims, ok := ctx.Value(introspectionClaimsKey{}).(map[string]any)
	if !ok || claims == nil {
		return false
	}

	raw := claims[a.spaceAdminClaimKey]
	if raw == nil {
		return false
	}

	roles, ok := raw.([]any)
	if !ok {
		return false
	}

	for _, r := range roles {
		if s, ok := r.(string); ok && s == "space-admin" {
			return true
		}
	}

	return false
}
