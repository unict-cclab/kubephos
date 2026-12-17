package managedplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var challengeParameter = regexp.MustCompile(`([a-z]+)="([^"]*)"`)

// anonymousRegistryToken answers the Bearer challenge of an OCI registry with an
// anonymous pull token. Only a token service on the registry's own host over HTTPS is
// trusted, so that a challenge cannot send the request elsewhere.
func anonymousRegistryToken(ctx context.Context, client *http.Client, resource, challenge string) (string, error) {
	scheme, parameters, found := strings.Cut(challenge, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", errors.New("chart returned HTTP status 401")
	}
	values := map[string]string{}
	for _, match := range challengeParameter.FindAllStringSubmatch(parameters, -1) {
		values[match[1]] = match[2]
	}
	target, err := url.Parse(resource)
	if err != nil {
		return "", err
	}
	realm, err := url.Parse(values["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host != target.Host {
		return "", errors.New("the chart registry asked for a token from an untrusted service")
	}
	query := realm.Query()
	for _, name := range []string{"service", "scope"} {
		if values[name] != "" {
			query.Set(name, values[name])
		}
	}
	realm.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("chart registry token returned HTTP status %d", response.StatusCode)
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&body); err != nil {
		return "", fmt.Errorf("read chart registry token: %w", err)
	}
	if body.Token == "" {
		body.Token = body.AccessToken
	}
	if body.Token == "" {
		return "", errors.New("chart registry returned no token")
	}
	return body.Token, nil
}
