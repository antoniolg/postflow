package postflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/antoniolg/postflow/internal/domain"
)

const (
	uploadChunkSize = 5 * 1024 * 1024
)

type XConfig struct {
	APIBaseURL    string
	UploadBaseURL string
	AuthBaseURL   string
	TokenURL      string
	ClientID      string
	ClientSecret  string
	AccessToken   string
}

type XClient struct {
	httpClient  *http.Client
	apiBaseURL  string
	uploadBase  string
	bearerToken string
}

func NewXClient(cfg XConfig) (*XClient, error) {
	apiBaseURL := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	if apiBaseURL == "" {
		apiBaseURL = "https://api.x.com"
	}
	uploadBase := strings.TrimRight(strings.TrimSpace(cfg.UploadBaseURL), "/")
	if uploadBase == "" {
		uploadBase = "https://upload.twitter.com"
	}
	accessToken := strings.TrimSpace(cfg.AccessToken)
	if accessToken == "" {
		return nil, errors.New("missing X access token")
	}

	return &XClient{
		httpClient:  &http.Client{Timeout: 60 * time.Second},
		apiBaseURL:  apiBaseURL,
		uploadBase:  uploadBase,
		bearerToken: accessToken,
	}, nil
}

func (c *XClient) Publish(ctx context.Context, post domain.Post, opts PublishOptions) (string, error) {
	postText := formatPostTextForPublish(post.Text)
	mediaIDs := make([]string, 0, len(post.Media))
	for _, media := range post.Media {
		mediaID, err := c.uploadChunked(ctx, media)
		if err != nil {
			return "", fmt.Errorf("upload media %s: %w", media.ID, err)
		}
		mediaIDs = append(mediaIDs, mediaID)
	}
	id, err := c.createStatus(ctx, postText, mediaIDs, opts)
	if err != nil {
		return "", fmt.Errorf("create post: %w", err)
	}
	return id, nil
}

func (c *XClient) uploadChunked(ctx context.Context, media domain.Media) (string, error) {
	return c.uploadChunkedOAuth2(ctx, media)
}

func (c *XClient) createStatus(ctx context.Context, text string, mediaIDs []string, opts PublishOptions) (string, error) {
	payload := map[string]any{
		"text": text,
	}
	if len(mediaIDs) > 0 {
		payload["media"] = map[string]any{
			"media_ids": mediaIDs,
		}
	}
	targetExternalID := strings.TrimSpace(opts.ParentExternalID)
	switch opts.Mode {
	case PublishModeReply:
		if targetExternalID != "" {
			payload["reply"] = map[string]any{
				"in_reply_to_tweet_id": targetExternalID,
			}
		}
	case PublishModeQuote:
		if targetExternalID == "" {
			return "", errors.New("x quote tweet requires target external id")
		}
		payload["quote_tweet_id"] = targetExternalID
	}
	bodyJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBaseURL+"/2/tweets", bytes.NewReader(bodyJSON))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorizeRequest(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("x create tweet failed: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
		IDStr string `json:"id_str"`
		ID    any    `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	if out.Data.ID != "" {
		return out.Data.ID, nil
	}
	if out.IDStr != "" {
		return out.IDStr, nil
	}
	if out.ID != nil {
		return fmt.Sprintf("%v", out.ID), nil
	}
	return "", errors.New("x create tweet response missing id")
}

func (c *XClient) authorizeRequest(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.bearerToken))
}

func mediaCategoryFor(m domain.Media) string {
	switch {
	case strings.EqualFold(strings.TrimSpace(m.MimeType), "image/gif"):
		return "tweet_gif"
	case strings.HasPrefix(strings.TrimSpace(m.MimeType), "video/"):
		return "tweet_video"
	default:
		return "tweet_image"
	}
}
