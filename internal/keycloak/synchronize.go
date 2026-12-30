package keycloak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// SynchronizeConfiguration updates only managed client settings, preserving the
// users, sessions, client IDs and unrelated client attributes. Of the realm it only
// turns on the protection against password guessing.
func (c *Client) SynchronizeConfiguration(ctx context.Context, username, password string) error {
	origin, err := url.Parse(c.config.ApplicationURL)
	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Hostname() == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return errors.New("application URL must be an HTTP(S) origin")
	}
	if username == "" || password == "" {
		return errors.New("Keycloak administrator credentials are required for configuration synchronization")
	}
	token, err := c.configurationAdminToken(ctx, username, password, 2*time.Second)
	if err != nil {
		return err
	}
	for _, client := range []struct {
		id, secret  string
		application bool
	}{{c.config.ClientID, c.config.ClientSecret, true}, {c.config.ManagementClientID, c.config.ManagementClientSecret, false}} {
		var representations []map[string]any
		endpoint := c.config.InternalURL + "/admin/realms/" + url.PathEscape(c.config.Realm) + "/clients"
		if err = c.configurationJSON(ctx, token.AccessToken, http.MethodGet, endpoint+"?clientId="+url.QueryEscape(client.id), nil, &representations); err != nil {
			return err
		}
		if len(representations) != 1 {
			return fmt.Errorf("expected one Keycloak client %q", client.id)
		}
		representation := representations[0]
		identifier, _ := representation["id"].(string)
		if identifier == "" {
			return errors.New("Keycloak client identifier is missing")
		}
		// Fetch the complete representation so PUT cannot discard unrelated settings.
		endpoint += "/" + url.PathEscape(identifier)
		if err = c.configurationJSON(ctx, token.AccessToken, http.MethodGet, endpoint, nil, &representation); err != nil {
			return err
		}
		if client.secret != "" {
			representation["secret"] = client.secret
		}
		if client.application {
			representation["rootUrl"] = c.config.ApplicationURL
			representation["baseUrl"] = c.config.ApplicationURL
			representation["redirectUris"] = []string{c.callbackURL()}
			representation["webOrigins"] = []string{c.config.ApplicationURL}
			attributes, _ := representation["attributes"].(map[string]any)
			if attributes == nil {
				attributes = map[string]any{}
			}
			attributes["post.logout.redirect.uris"] = c.config.ApplicationURL
			representation["attributes"] = attributes
		}
		if err = c.configurationJSON(ctx, token.AccessToken, http.MethodPut, endpoint, representation, nil); err != nil {
			return err
		}
	}
	return c.limitPasswordAttempts(ctx, token.AccessToken)
}

// limitPasswordAttempts makes an account wait after ten wrong passwords: a minute, then a
// minute more for every ten, up to fifteen. It never locks an account for good, since anyone
// can get the password of someone else wrong, and keeps the limits of a realm that has some.
func (c *Client) limitPasswordAttempts(ctx context.Context, token string) error {
	endpoint := c.config.InternalURL + "/admin/realms/" + url.PathEscape(c.config.Realm)
	var realm struct {
		Protected bool `json:"bruteForceProtected"`
	}
	if err := c.configurationJSON(ctx, token, http.MethodGet, endpoint, nil, &realm); err != nil || realm.Protected {
		return err
	}
	// Keycloak leaves the settings that are not sent as they are.
	return c.configurationJSON(ctx, token, http.MethodPut, endpoint, map[string]any{
		"bruteForceProtected": true, "permanentLockout": false,
		"failureFactor": 10, "waitIncrementSeconds": 60, "maxFailureWaitSeconds": 900,
	}, nil)
}

func (c *Client) configurationJSON(ctx context.Context, token, method, endpoint string, payload, target any) error {
	var body io.Reader
	if payload != nil {
		value, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(value)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("Keycloak configuration request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Keycloak configuration %s failed: %s", method, response.Status)
	}
	if target != nil {
		return json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(target)
	}
	return nil
}

// PostgreSQL can be recreated while Keycloak still holds old pooled connections.
// Retry temporary availability failures, never rejected credentials or raw responses.
func (c *Client) configurationAdminToken(ctx context.Context, username, password string, delay time.Duration) (tokenResponse, error) {
	for attempt := 0; attempt < 10; attempt++ {
		var token tokenResponse
		err := c.form(ctx, c.config.InternalURL+"/realms/master/protocol/openid-connect/token", url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {username}, "password": {password}}, &token)
		if err == nil {
			if token.AccessToken == "" {
				return token, errors.New("Keycloak returned an incomplete administrator session")
			}
			return token, nil
		}
		if ctx.Err() != nil {
			return tokenResponse{}, errors.New("Keycloak synchronization was interrupted or timed out")
		}
		var status *responseStatusError
		var network *url.Error
		transient := errors.As(err, &network)
		if errors.As(err, &status) {
			if status.status == 400 || status.status == 401 {
				return tokenResponse{}, errors.New("cannot authenticate Keycloak configuration administrator; check its username and password")
			}
			transient = status.status >= 500 || status.status == http.StatusTooManyRequests
		}
		if !transient {
			return tokenResponse{}, errors.New("could not authenticate with Keycloak; check the identity service")
		}
		if attempt == 9 {
			break
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return tokenResponse{}, errors.New("Keycloak synchronization was interrupted or timed out")
		case <-timer.C:
		}
	}
	return tokenResponse{}, errors.New("Keycloak is temporarily unavailable; retry the update once the identity service is ready")
}
