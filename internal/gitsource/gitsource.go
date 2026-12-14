// Package gitsource reads exact commits of Git repositories on the allowed hosts, with an
// optional access token for private repositories. The token is passed to git through the
// environment, as an HTTP header for that repository only: it never appears in a command
// line, a URL or an error message.
package gitsource

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

var commitExpression = regexp.MustCompile(`^[0-9a-f]{40}$`)

// checkoutTimeout bounds the fetch of one commit, so that a huge repository cannot hold
// the KubePhos server.
const checkoutTimeout = 10 * time.Minute

// hardening is the Git configuration of every command: HTTPS only, for submodules and
// redirects too; no hooks; no filters or credential helpers from the user configuration.
var hardening = [][2]string{
	{"protocol.allow", "never"},
	{"protocol.https.allow", "always"},
	{"core.hooksPath", "/dev/null"},
	{"core.fsmonitor", "false"},
	{"credential.helper", ""},
	{"submodule.recurse", "false"},
}
var branchExpression = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)*$`)

// Repository is a Git repository read over HTTPS, with Token when it is private.
type Repository struct {
	URL   string
	Token string
}

// ValidCommit reports whether value is a full lowercase commit SHA.
func ValidCommit(value string) bool {
	return commitExpression.MatchString(value)
}

// ValidateURL accepts an HTTPS repository URL, without credentials, query or fragment,
// on a host allowed by KUBEPHOS_BUILD_ALLOWED_GIT_HOSTS (github.com by default).
func ValidateURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Trim(parsed.Path, "/") == "" || strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("repository URL must be an HTTPS URL without credentials, query or fragment")
	}
	return ValidateHost(parsed.Host)
}

// ValidateHost accepts the hosts listed in KUBEPHOS_BUILD_ALLOWED_GIT_HOSTS, or github.com.
func ValidateHost(host string) error {
	allowed := map[string]bool{"github.com": true}
	if configured := strings.TrimSpace(os.Getenv("KUBEPHOS_BUILD_ALLOWED_GIT_HOSTS")); configured != "" {
		allowed = map[string]bool{}
		for _, value := range strings.Split(configured, ",") {
			if value = strings.ToLower(strings.TrimSpace(value)); value != "" {
				allowed[value] = true
			}
		}
	}
	host = strings.ToLower(host)
	if allowed[host] {
		return nil
	}
	values := make([]string, 0, len(allowed))
	for value := range allowed {
		values = append(values, value)
	}
	sort.Strings(values)
	return fmt.Errorf("Git host %q is not allowed; allowed hosts: %s", host, strings.Join(values, ", "))
}

// ValidateBranch accepts a branch name of letters, digits, dots, dashes, underscores and slashes.
func ValidateBranch(branch string) error {
	if len(branch) > 200 || !branchExpression.MatchString(branch) || strings.Contains(branch, "..") || strings.HasSuffix(branch, ".lock") {
		return errors.New("branch name is invalid")
	}
	return nil
}

// Resolve returns the commit the branch points to now.
func (r Repository) Resolve(ctx context.Context, branch string) (string, error) {
	if err := ValidateURL(r.URL); err != nil {
		return "", err
	}
	if err := ValidateBranch(branch); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	output, err := r.git(ctx, "ls-remote", "--exit-code", r.URL, "refs/heads/"+branch)
	if err != nil {
		return "", r.failure("read branch "+branch, output, err)
	}
	fields := strings.Fields(string(output))
	if len(fields) < 2 || !ValidCommit(fields[0]) || fields[1] != "refs/heads/"+branch {
		return "", fmt.Errorf("branch %s was not found", branch)
	}
	return fields[0], nil
}

// Checkout fetches exactly the commit into the empty directory and verifies it.
func (r Repository) Checkout(ctx context.Context, commit, directory string) error {
	if err := ValidateURL(r.URL); err != nil {
		return err
	}
	if !ValidCommit(commit) {
		return errors.New("commit must be a full lowercase 40-character SHA")
	}
	ctx, cancel := context.WithTimeout(ctx, checkoutTimeout)
	defer cancel()
	for _, arguments := range [][]string{
		{"init", "--quiet", directory},
		{"-C", directory, "remote", "add", "origin", r.URL},
		{"-c", "protocol.version=2", "-C", directory, "fetch", "--quiet", "--depth=1", "origin", commit},
		{"-C", directory, "checkout", "--quiet", "--detach", "FETCH_HEAD"},
	} {
		if output, err := r.git(ctx, arguments...); err != nil {
			return r.failure("fetch commit "+commit[:12], output, err)
		}
	}
	output, err := r.git(ctx, "-C", directory, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(string(output)) != commit {
		return errors.New("fetched source does not match the requested commit")
	}
	return nil
}

func (r Repository) git(ctx context.Context, arguments ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "git", arguments...)
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_LFS_SKIP_SMUDGE=1", "GIT_PROTOCOL_FROM_USER=0")
	settings := hardening
	if r.Token != "" {
		header := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+r.Token))
		settings = append(slices.Clone(hardening), [2]string{"http." + r.URL + ".extraHeader", header})
	}
	command.Env = append(command.Env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(settings)))
	for index, setting := range settings {
		command.Env = append(command.Env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", index, setting[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", index, setting[1]))
	}
	output := &bytes.Buffer{}
	command.Stdout = output
	command.Stderr = output
	err := command.Run()
	return output.Bytes(), err
}

// failure explains a failed git command, telling a private repository apart, without the token.
func (r Repository) failure(action string, output []byte, err error) error {
	message := strings.TrimSpace(string(output))
	if r.Token != "" {
		message = strings.ReplaceAll(message, r.Token, "••••")
	}
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "authentication failed") || strings.Contains(lower, "could not read username") || strings.Contains(lower, "repository not found") || strings.Contains(lower, "403"):
		if r.Token == "" {
			return fmt.Errorf("%s: the repository is private or does not exist; add an access token that can read it", action)
		}
		return fmt.Errorf("%s: the access token cannot read this repository", action)
	case message == "":
		message = err.Error()
	}
	if len(message) > 1024 {
		message = message[len(message)-1024:]
	}
	return fmt.Errorf("%s: %s", action, message)
}
