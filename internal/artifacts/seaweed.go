package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	endpoint string
	client   *http.Client
}

type Stored struct {
	Key    string
	Digest string
	Size   int64
}

// transferTimeout leaves a slow disk the time to store or return the largest artifact.
const transferTimeout = 2 * time.Minute

func New(endpoint string) *Client {
	return &Client{endpoint: strings.TrimRight(endpoint, "/"), client: &http.Client{Timeout: transferTimeout}}
}

func (c *Client) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/", nil)
	if err != nil {
		return err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 400 {
		return fmt.Errorf("artifact storage returned %s", response.Status)
	}
	return nil
}

func (c *Client) Put(ctx context.Context, key, filename, mediaType string, value []byte) (Stored, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return Stored{}, err
	}
	if _, err := part.Write(value); err != nil {
		return Stored{}, err
	}
	if err := writer.WriteField("Content-Type", mediaType); err != nil {
		return Stored{}, err
	}
	if err := writer.Close(); err != nil {
		return Stored{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+normalizeKey(key), &body)
	if err != nil {
		return Stored{}, err
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := c.client.Do(request)
	if err != nil {
		return Stored{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return Stored{}, fmt.Errorf("artifact upload returned %s: %s", response.Status, strings.TrimSpace(string(message)))
	}
	digest := sha256.Sum256(value)
	return Stored{Key: normalizeKey(key), Digest: "sha256:" + hex.EncodeToString(digest[:]), Size: int64(len(value))}, nil
}

func (c *Client) Get(ctx context.Context, key string) (io.ReadCloser, string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+normalizeKey(key), nil)
	if err != nil {
		return nil, "", err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return nil, "", err
	}
	if response.StatusCode != http.StatusOK {
		defer response.Body.Close()
		return nil, "", fmt.Errorf("artifact download returned %s", response.Status)
	}
	return response.Body, response.Header.Get("Content-Type"), nil
}

// Delete removes an object or a complete operation directory. Missing objects
// are already deleted, so durable deletion jobs can safely retry after a crash.
func (c *Client) Delete(ctx context.Context, key string) error {
	key = normalizeKey(key)
	if !(strings.HasPrefix(key, "/kubephos/operations/op_") || strings.HasPrefix(key, "/experiments/exp_")) || strings.Contains(key, "..") || strings.ContainsAny(key, "?%#") {
		return fmt.Errorf("invalid artifact deletion key")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.endpoint+key+"?recursive=true", nil)
	if err != nil {
		return err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("artifact deletion returned %s", response.Status)
	}
	return nil
}

func (c *Client) ReadVerified(ctx context.Context, key, expectedDigest string, expectedSize int64) ([]byte, error) {
	if expectedSize < 0 || expectedSize > MaxArtifactBytes+1024 {
		return nil, fmt.Errorf("stored artifact size %d is outside the permitted range", expectedSize)
	}
	reader, _, err := c.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	value, err := io.ReadAll(io.LimitReader(reader, MaxArtifactBytes+1025))
	if err != nil {
		return nil, err
	}
	if len(value) > MaxArtifactBytes+1024 {
		return nil, fmt.Errorf("stored artifact exceeds %d bytes", MaxArtifactBytes+1024)
	}
	if err := Verify(value, expectedDigest, expectedSize); err != nil {
		return nil, err
	}
	return value, nil
}

func OperationKey(operationID, filename string) string {
	return "/kubephos/operations/" + url.PathEscape(operationID) + "/" + url.PathEscape(filename)
}

func StepOutputKey(operationID, stepID, outputName string) string {
	return "/kubephos/operations/" + url.PathEscape(operationID) + "/steps/" + url.PathEscape(stepID) + "/" + url.PathEscape(outputName) + ".json"
}

func normalizeKey(key string) string {
	if strings.HasPrefix(key, "/") {
		return key
	}
	return "/" + key
}
