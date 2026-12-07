package postflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/antoniolg/postflow/internal/domain"
)

type LinkedInProviderConfig struct {
	ClientID     string
	ClientSecret string
	AuthBaseURL  string
	APIBaseURL   string
}

type LinkedInProvider struct {
	cfg                       LinkedInProviderConfig
	client                    *http.Client
	allowUnsafeArticleFetches bool
}

const linkedInPersonalOAuthScope = "openid profile w_member_social"
const linkedInOrganizationOAuthScope = linkedInPersonalOAuthScope + " rw_organization_admin w_organization_social r_organization_social"
const linkedInRESTVersion = "202601"

func NewLinkedInProvider(cfg LinkedInProviderConfig) *LinkedInProvider {
	if strings.TrimSpace(cfg.AuthBaseURL) == "" {
		cfg.AuthBaseURL = "https://www.linkedin.com"
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = "https://api.linkedin.com"
	}
	return &LinkedInProvider{
		cfg:    cfg,
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

func (p *LinkedInProvider) Platform() domain.Platform {
	return domain.PlatformLinkedIn
}

func (p *LinkedInProvider) ValidateDraft(_ context.Context, _ domain.SocialAccount, draft Draft) ([]string, error) {
	warnings := make([]string, 0, 2)
	if len(draft.Media) > 9 {
		return nil, fmt.Errorf("linkedin supports up to 9 image attachments per post")
	}
	imageCount := 0
	videoCount := 0
	for _, media := range draft.Media {
		if isImageMedia(media) {
			imageCount++
			continue
		}
		if isVideoMedia(media) {
			videoCount++
			continue
		}
		return nil, fmt.Errorf("linkedin requires image or video media")
	}
	if videoCount > 1 {
		return nil, fmt.Errorf("linkedin supports a single video per post in this release")
	}
	if videoCount > 0 && imageCount > 0 {
		return nil, fmt.Errorf("linkedin does not support mixing images and video in this release")
	}
	if firstURL := extractFirstURL(draft.Text); firstURL != "" {
		if len(draft.Media) > 0 {
			warnings = append(warnings, "LinkedIn media takes precedence; link unfurl will be skipped")
		} else {
			warnings = append(warnings, "LinkedIn will try article unfurl at publish time")
		}
	}
	return warnings, nil
}

func (p *LinkedInProvider) Publish(ctx context.Context, account domain.SocialAccount, credentials Credentials, post domain.Post, opts PublishOptions) (PublishResult, error) {
	postText := formatPostTextForPublishKeeping(post.Text, linkedInMentionPattern)
	token := strings.TrimSpace(credentials.AccessToken)
	if token == "" {
		return PublishResult{}, fmt.Errorf("linkedin access token missing")
	}
	actorURN := linkedinActorURN(account)
	if actorURN == "" {
		return PublishResult{}, fmt.Errorf("linkedin external account id is required")
	}
	if opts.Mode == PublishModeQuote {
		return PublishResult{}, fmt.Errorf("linkedin does not support quote posts")
	}
	if opts.Mode == PublishModeComment {
		if len(post.Media) > 0 {
			return PublishResult{}, fmt.Errorf("linkedin thread comments do not support media in this release")
		}
		parentExternalID := strings.TrimSpace(opts.ParentExternalID)
		if parentExternalID == "" {
			return PublishResult{}, fmt.Errorf("linkedin parent external id is required for comment mode")
		}
		return p.publishComment(ctx, token, actorURN, parentExternalID, postText)
	}
	if len(post.Media) == 0 {
		if result, published, err := p.tryPublishArticlePost(ctx, token, actorURN, postText); err == nil && published {
			return result, nil
		}
	}
	return p.publishUGCRootPost(ctx, token, actorURN, postText, post.Media)
}

func (p *LinkedInProvider) publishUGCRootPost(ctx context.Context, token, actorURN, postText string, media []domain.Media) (PublishResult, error) {
	assetURNs := make([]string, 0, len(media))
	videoCount := 0
	for _, media := range media {
		if isVideoMedia(media) {
			videoCount++
		}
	}
	if videoCount > 1 {
		return PublishResult{}, fmt.Errorf("linkedin supports a single video per post in this release")
	}
	if videoCount > 0 && len(media) > 1 {
		return PublishResult{}, fmt.Errorf("linkedin does not support mixing images and video in this release")
	}
	for _, media := range media {
		var (
			assetURN string
			err      error
		)
		switch {
		case isImageMedia(media):
			assetURN, err = p.uploadAsset(ctx, actorURN, token, media, "urn:li:digitalmediaRecipe:feedshare-image")
		case isVideoMedia(media):
			assetURN, err = p.uploadAsset(ctx, actorURN, token, media, "urn:li:digitalmediaRecipe:feedshare-video")
		default:
			return PublishResult{}, fmt.Errorf("linkedin requires image or video media")
		}
		if err != nil {
			return PublishResult{}, err
		}
		assetURNs = append(assetURNs, assetURN)
	}
	commentary, commentaryText := linkedInAttributedText(postText)
	shareCategory := "NONE"
	mediaPayload := make([]map[string]any, 0, len(assetURNs))
	if len(assetURNs) > 0 {
		shareCategory = "IMAGE"
		if videoCount > 0 {
			shareCategory = "VIDEO"
		}
		for _, urn := range assetURNs {
			mediaPayload = append(mediaPayload, map[string]any{
				"status": "READY",
				"media":  urn,
				"title":  map[string]any{"text": firstNonEmpty(strings.TrimSpace(commentaryText), "LinkedIn media post")},
			})
		}
	}
	payload := map[string]any{
		"author":         actorURN,
		"lifecycleState": "PUBLISHED",
		"specificContent": map[string]any{
			"com.linkedin.ugc.ShareContent": map[string]any{
				"shareCommentary":    commentary,
				"shareMediaCategory": shareCategory,
				"media":              mediaPayload,
			},
		},
		"visibility": map[string]any{"com.linkedin.ugc.MemberNetworkVisibility": "PUBLIC"},
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.cfg.APIBaseURL, "/")+"/v2/ugcPosts", bytes.NewReader(raw))
	if err != nil {
		return PublishResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")

	resp, err := p.client.Do(req)
	if err != nil {
		return PublishResult{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return PublishResult{}, fmt.Errorf("linkedin publish failed: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	externalID := strings.TrimSpace(resp.Header.Get("x-restli-id"))
	if externalID != "" {
		return PublishResult{
			ExternalID:   externalID,
			PublishedURL: p.bestEffortLinkedInPermalink(ctx, token, externalID),
		}, nil
	}
	var out struct {
		ID string `json:"id"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &out)
	}
	if strings.TrimSpace(out.ID) == "" {
		externalID = fmt.Sprintf("linkedin_%d", time.Now().Unix())
		return PublishResult{ExternalID: externalID}, nil
	}
	externalID = strings.TrimSpace(out.ID)
	return PublishResult{
		ExternalID:   externalID,
		PublishedURL: p.bestEffortLinkedInPermalink(ctx, token, externalID),
	}, nil
}

func (p *LinkedInProvider) publishComment(ctx context.Context, accessToken, actorURN, parentExternalID, text string) (PublishResult, error) {
	target := normalizeLinkedInTargetURN(parentExternalID)
	if target == "" {
		return PublishResult{}, fmt.Errorf("linkedin comment target is required")
	}
	objectURN := target
	message, _ := linkedInAttributedText(strings.TrimSpace(text))
	payload := map[string]any{
		"actor":   strings.TrimSpace(actorURN),
		"object":  target,
		"message": message,
	}
	if parentCommentURN, ok := linkedinParentCommentURN(target); ok {
		payload["parentComment"] = parentCommentURN
		if rootObjectURN := linkedinCommentObjectURN(parentCommentURN); rootObjectURN != "" {
			payload["object"] = rootObjectURN
			objectURN = rootObjectURN
		}
	}
	raw, _ := json.Marshal(payload)
	endpoint := strings.TrimRight(p.cfg.APIBaseURL, "/") + "/v2/socialActions/" + url.PathEscape(target) + "/comments"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return PublishResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return PublishResult{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return PublishResult{}, fmt.Errorf("linkedin comment failed: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		ID         string `json:"id"`
		CommentURN string `json:"commentUrn"`
		Object     string `json:"object"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &out)
	}
	if commentURN := strings.TrimSpace(out.CommentURN); commentURN != "" {
		return PublishResult{ExternalID: commentURN}, nil
	}
	responseObjectURN := strings.TrimSpace(out.Object)
	if responseObjectURN == "" {
		responseObjectURN = objectURN
	}
	externalID := strings.TrimSpace(resp.Header.Get("x-restli-id"))
	if externalID != "" {
		if synthesized := buildLinkedInCommentURN(responseObjectURN, externalID); synthesized != "" {
			return PublishResult{ExternalID: synthesized}, nil
		}
		return PublishResult{ExternalID: externalID}, nil
	}
	if synthesized := buildLinkedInCommentURN(responseObjectURN, strings.TrimSpace(out.ID)); synthesized != "" {
		return PublishResult{ExternalID: synthesized}, nil
	}
	if strings.TrimSpace(out.ID) == "" {
		return PublishResult{}, fmt.Errorf("linkedin comment response missing id")
	}
	return PublishResult{ExternalID: strings.TrimSpace(out.ID)}, nil
}

func (p *LinkedInProvider) bestEffortLinkedInPermalink(ctx context.Context, accessToken, externalID string) string {
	targetURN := normalizeLinkedInTargetURN(externalID)
	if targetURN == "" {
		return ""
	}
	if strings.HasPrefix(targetURN, "urn:li:share:") || strings.HasPrefix(targetURN, "urn:li:ugcPost:") {
		return "https://www.linkedin.com/feed/update/" + targetURN + "/"
	}
	if !strings.HasPrefix(targetURN, "urn:li:") {
		targetURN = "urn:li:ugcPost:" + targetURN
	}

	values := url.Values{}
	values.Set("viewContext", "AUTHOR")
	values.Set("projection", "(permalink,permalinkUrl,permalink_url,permalinkSuffix,activity,activityUrn)")
	endpoint := strings.TrimRight(p.cfg.APIBaseURL, "/") + "/v2/ugcPosts/" + url.PathEscape(targetURN) + "?" + values.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")
	resp, err := p.client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return ""
	}
	for _, key := range []string{"permalink", "permalinkUrl", "permalink_url"} {
		if raw, ok := out[key].(string); ok && strings.TrimSpace(raw) != "" {
			return strings.TrimSpace(raw)
		}
	}
	activity := stringValue(out, "activityUrn")
	if activity == "" {
		activity = stringValue(out, "activity")
	}
	activity = strings.TrimSpace(activity)
	if activity == "" {
		return ""
	}
	return "https://www.linkedin.com/feed/update/" + activity + "/"
}

func stringValue(obj map[string]any, key string) string {
	if obj == nil {
		return ""
	}
	raw, ok := obj[key]
	if !ok || raw == nil {
		return ""
	}
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value)
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", value))
	}
}

func normalizeLinkedInTargetURN(raw string) string {
	target := strings.TrimSpace(raw)
	if target == "" {
		return ""
	}
	if decoded, err := url.PathUnescape(target); err == nil && strings.TrimSpace(decoded) != "" {
		target = strings.TrimSpace(decoded)
	}
	return target
}

func linkedinParentCommentURN(target string) (string, bool) {
	target = strings.TrimSpace(target)
	return target, strings.HasPrefix(target, "urn:li:comment:")
}

func linkedinCommentObjectURN(commentURN string) string {
	commentURN = strings.TrimSpace(commentURN)
	const prefix = "urn:li:comment:("
	if !strings.HasPrefix(commentURN, prefix) || !strings.HasSuffix(commentURN, ")") {
		return ""
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(commentURN, prefix), ")")
	comma := strings.LastIndex(inner, ",")
	if comma <= 0 {
		return ""
	}
	return strings.TrimSpace(inner[:comma])
}

func buildLinkedInCommentURN(objectURN, commentID string) string {
	objectURN = strings.TrimSpace(objectURN)
	commentID = strings.TrimSpace(commentID)
	if objectURN == "" || commentID == "" {
		return ""
	}
	return fmt.Sprintf("urn:li:comment:(%s,%s)", objectURN, commentID)
}

func (p *LinkedInProvider) uploadAsset(ctx context.Context, ownerURN, accessToken string, media domain.Media, recipe string) (string, error) {
	ownerURN = strings.TrimSpace(ownerURN)
	if ownerURN == "" {
		return "", fmt.Errorf("linkedin asset owner is required")
	}
	registerPayload := map[string]any{
		"registerUploadRequest": map[string]any{
			"owner":   ownerURN,
			"recipes": []string{strings.TrimSpace(recipe)},
			"serviceRelationships": []map[string]string{{
				"relationshipType": "OWNER",
				"identifier":       "urn:li:userGeneratedContent",
			}},
		},
	}
	raw, _ := json.Marshal(registerPayload)
	registerReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.cfg.APIBaseURL, "/")+"/v2/assets?action=registerUpload", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	registerReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	registerReq.Header.Set("Content-Type", "application/json")
	registerReq.Header.Set("X-Restli-Protocol-Version", "2.0.0")
	registerResp, err := p.client.Do(registerReq)
	if err != nil {
		return "", err
	}
	defer registerResp.Body.Close()
	registerBody, _ := io.ReadAll(io.LimitReader(registerResp.Body, 2<<20))
	if registerResp.StatusCode >= 300 {
		return "", fmt.Errorf("linkedin register upload failed: status=%d body=%s", registerResp.StatusCode, strings.TrimSpace(string(registerBody)))
	}
	var registerOut struct {
		Value struct {
			Asset           string `json:"asset"`
			UploadMechanism map[string]struct {
				UploadURL string `json:"uploadUrl"`
			} `json:"uploadMechanism"`
		} `json:"value"`
	}
	if err := json.Unmarshal(registerBody, &registerOut); err != nil {
		return "", err
	}
	assetURN := strings.TrimSpace(registerOut.Value.Asset)
	if assetURN == "" {
		return "", fmt.Errorf("linkedin register upload missing asset urn")
	}
	uploadURL := ""
	for _, mechanism := range registerOut.Value.UploadMechanism {
		uploadURL = strings.TrimSpace(mechanism.UploadURL)
		if uploadURL != "" {
			break
		}
	}
	if uploadURL == "" {
		return "", fmt.Errorf("linkedin register upload missing upload url")
	}

	content, contentType, err := readLinkedInMedia(media)
	if err != nil {
		return "", err
	}
	uploadReq, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(content))
	if err != nil {
		return "", err
	}
	if contentType != "" {
		uploadReq.Header.Set("Content-Type", contentType)
	}
	uploadResp, err := p.client.Do(uploadReq)
	if err != nil {
		return "", err
	}
	defer uploadResp.Body.Close()
	uploadBody, _ := io.ReadAll(io.LimitReader(uploadResp.Body, 2<<20))
	if uploadResp.StatusCode >= 300 {
		return "", fmt.Errorf("linkedin media upload failed: status=%d body=%s", uploadResp.StatusCode, strings.TrimSpace(string(uploadBody)))
	}
	return assetURN, nil
}

func readLinkedInMedia(media domain.Media) ([]byte, string, error) {
	path := strings.TrimSpace(media.StoragePath)
	if path == "" {
		return nil, "", fmt.Errorf("linkedin media %s has empty storage path", strings.TrimSpace(media.ID))
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	contentType := strings.TrimSpace(media.MimeType)
	if contentType == "" {
		ext := strings.ToLower(strings.TrimSpace(filepath.Ext(firstNonEmpty(strings.TrimSpace(media.OriginalName), filepath.Base(path)))))
		if ext != "" {
			contentType = strings.TrimSpace(mime.TypeByExtension(ext))
		}
	}
	if contentType == "" {
		contentType = http.DetectContentType(content)
	}
	return content, contentType, nil
}

func (p *LinkedInProvider) RefreshIfNeeded(ctx context.Context, _ domain.SocialAccount, credentials Credentials) (Credentials, bool, error) {
	if credentials.ExpiresAt == nil {
		return credentials, false, nil
	}
	if credentials.RefreshToken == "" {
		return credentials, false, nil
	}
	if credentials.ExpiresAt.After(time.Now().UTC().Add(5 * time.Minute)) {
		return credentials, false, nil
	}
	values := url.Values{}
	values.Set("grant_type", "refresh_token")
	values.Set("refresh_token", credentials.RefreshToken)
	values.Set("client_id", p.cfg.ClientID)
	values.Set("client_secret", p.cfg.ClientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.cfg.AuthBaseURL, "/")+"/oauth/v2/accessToken", strings.NewReader(values.Encode()))
	if err != nil {
		return credentials, false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		return credentials, false, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return credentials, false, fmt.Errorf("linkedin refresh failed: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var tokenResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Scope        string `json:"scope"`
		TokenType    string `json:"token_type"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return credentials, false, err
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return credentials, false, fmt.Errorf("linkedin refresh returned empty access token")
	}
	updated := credentials
	updated.AccessToken = strings.TrimSpace(tokenResp.AccessToken)
	if strings.TrimSpace(tokenResp.RefreshToken) != "" {
		updated.RefreshToken = strings.TrimSpace(tokenResp.RefreshToken)
	}
	if tokenResp.ExpiresIn > 0 {
		expiresAt := time.Now().UTC().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
		updated.ExpiresAt = &expiresAt
	}
	updated.Scope = strings.TrimSpace(tokenResp.Scope)
	updated.TokenType = strings.TrimSpace(tokenResp.TokenType)
	return updated, true, nil
}

func (p *LinkedInProvider) StartOAuth(_ context.Context, in OAuthStartInput) (OAuthStartOutput, error) {
	if strings.TrimSpace(p.cfg.ClientID) == "" || strings.TrimSpace(p.cfg.ClientSecret) == "" {
		return OAuthStartOutput{}, fmt.Errorf("linkedin oauth not configured")
	}
	values := url.Values{}
	values.Set("response_type", "code")
	values.Set("client_id", p.cfg.ClientID)
	values.Set("redirect_uri", in.RedirectURL)
	values.Set("state", in.State)
	values.Set("scope", linkedInOAuthScope(in.AccountKind))
	values.Set("prompt", "consent")
	return OAuthStartOutput{AuthURL: strings.TrimRight(p.cfg.AuthBaseURL, "/") + "/oauth/v2/authorization?" + values.Encode()}, nil
}

func (p *LinkedInProvider) HandleOAuthCallback(ctx context.Context, in OAuthCallbackInput) ([]ConnectedAccount, error) {
	values := url.Values{}
	values.Set("grant_type", "authorization_code")
	values.Set("code", in.Code)
	values.Set("redirect_uri", in.RedirectURL)
	values.Set("client_id", p.cfg.ClientID)
	values.Set("client_secret", p.cfg.ClientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.cfg.AuthBaseURL, "/")+"/oauth/v2/accessToken", strings.NewReader(values.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("linkedin token exchange failed: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var tokenResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Scope        string `json:"scope"`
		TokenType    string `json:"token_type"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return nil, err
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return nil, fmt.Errorf("linkedin token exchange returned empty access token")
	}

	memberID, displayName, err := p.fetchMemberProfile(ctx, tokenResp.AccessToken)
	if err != nil {
		return nil, err
	}
	creds := Credentials{
		AccessToken:  strings.TrimSpace(tokenResp.AccessToken),
		RefreshToken: strings.TrimSpace(tokenResp.RefreshToken),
		Scope:        strings.TrimSpace(tokenResp.Scope),
		TokenType:    strings.TrimSpace(tokenResp.TokenType),
	}
	if tokenResp.ExpiresIn > 0 {
		expiresAt := time.Now().UTC().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
		creds.ExpiresAt = &expiresAt
	}
	accounts := []ConnectedAccount{{
		Platform:          domain.PlatformLinkedIn,
		AccountKind:       domain.AccountKindPersonal,
		DisplayName:       displayName,
		ExternalAccountID: memberID,
		Credentials:       creds,
	}}
	if linkedInScopeIncludesOrganizationAccess(tokenResp.Scope) {
		organizations, err := p.fetchOrganizations(ctx, tokenResp.AccessToken)
		if err != nil {
			return nil, fmt.Errorf("linkedin organization discovery failed: %w", err)
		}
		for _, org := range organizations {
			orgID := strings.TrimSpace(org.ID)
			if orgID == "" {
				continue
			}
			accounts = append(accounts, ConnectedAccount{
				Platform:          domain.PlatformLinkedIn,
				AccountKind:       domain.AccountKindOrganization,
				DisplayName:       firstNonEmpty(strings.TrimSpace(org.Name), "LinkedIn organization "+orgID),
				ExternalAccountID: orgID,
				Credentials:       creds,
			})
		}
	}
	return accounts, nil
}

func (p *LinkedInProvider) fetchMemberProfile(ctx context.Context, accessToken string) (memberID, displayName string, err error) {
	memberID, displayName, err = p.fetchMemberProfileFromUserInfo(ctx, accessToken)
	if err == nil {
		return memberID, displayName, nil
	}

	legacyID, legacyName, legacyErr := p.fetchMemberProfileFromMe(ctx, accessToken)
	if legacyErr == nil {
		return legacyID, legacyName, nil
	}

	return "", "", fmt.Errorf("linkedin profile fetch failed (userinfo and me): userinfo_error=%v me_error=%v", err, legacyErr)
}

func (p *LinkedInProvider) fetchMemberProfileFromUserInfo(ctx context.Context, accessToken string) (memberID, displayName string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.cfg.APIBaseURL, "/")+"/v2/userinfo", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	resp, err := p.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("userinfo status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var userinfo struct {
		Sub       string `json:"sub"`
		Name      string `json:"name"`
		GivenName string `json:"given_name"`
		Family    string `json:"family_name"`
	}
	if err := json.Unmarshal(body, &userinfo); err != nil {
		return "", "", err
	}
	memberID = strings.TrimSpace(userinfo.Sub)
	if memberID == "" {
		return "", "", fmt.Errorf("userinfo response missing sub")
	}
	displayName = strings.TrimSpace(userinfo.Name)
	if displayName == "" {
		displayName = strings.TrimSpace(strings.TrimSpace(userinfo.GivenName) + " " + strings.TrimSpace(userinfo.Family))
	}
	if displayName == "" {
		displayName = "LinkedIn " + memberID
	}
	return memberID, displayName, nil
}

func (p *LinkedInProvider) fetchMemberProfileFromMe(ctx context.Context, accessToken string) (memberID, displayName string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.cfg.APIBaseURL, "/")+"/v2/me", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("me status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var me struct {
		ID                 string `json:"id"`
		LocalizedFirstName string `json:"localizedFirstName"`
		LocalizedLastName  string `json:"localizedLastName"`
	}
	if err := json.Unmarshal(body, &me); err != nil {
		return "", "", err
	}
	memberID = strings.TrimSpace(me.ID)
	if memberID == "" {
		return "", "", fmt.Errorf("linkedin profile response missing id")
	}
	displayName = strings.TrimSpace(strings.TrimSpace(me.LocalizedFirstName) + " " + strings.TrimSpace(me.LocalizedLastName))
	if displayName == "" {
		displayName = "LinkedIn " + memberID
	}
	return memberID, displayName, nil
}

type linkedInOrganization struct {
	ID   string
	Name string
}

func (p *LinkedInProvider) fetchOrganizations(ctx context.Context, accessToken string) ([]linkedInOrganization, error) {
	return p.fetchOrganizationsREST(ctx, accessToken)
}

func (p *LinkedInProvider) fetchOrganizationsREST(ctx context.Context, accessToken string) ([]linkedInOrganization, error) {
	organizationIDs := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	start := 0
	for {
		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodGet,
			fmt.Sprintf(
				"%s/rest/organizationAcls?q=roleAssignee&state=APPROVED&count=100&start=%d",
				strings.TrimRight(p.cfg.APIBaseURL, "/"),
				start,
			),
			nil,
		)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
		req.Header.Set("X-Restli-Protocol-Version", "2.0.0")
		req.Header.Set("LinkedIn-Version", linkedInRESTVersion)

		resp, err := p.client.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("organization acl status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var out struct {
			Elements []struct {
				Role               string `json:"role"`
				Organization       string `json:"organization"`
				OrganizationTarget string `json:"organizationTarget"`
			} `json:"elements"`
			Paging struct {
				Count int `json:"count"`
				Start int `json:"start"`
			} `json:"paging"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, err
		}
		for _, element := range out.Elements {
			if !linkedInRoleCanPublishOrganization(element.Role) {
				continue
			}
			orgID := linkedInOrganizationID(firstNonEmpty(element.OrganizationTarget, element.Organization))
			if orgID == "" {
				continue
			}
			if _, ok := seen[orgID]; ok {
				continue
			}
			seen[orgID] = struct{}{}
			organizationIDs = append(organizationIDs, orgID)
		}
		if len(out.Elements) == 0 || len(out.Elements) < 100 {
			break
		}
		start += len(out.Elements)
	}
	if len(organizationIDs) == 0 {
		return nil, nil
	}
	return p.fetchOrganizationLookup(ctx, accessToken, organizationIDs)
}

func (p *LinkedInProvider) fetchOrganizationLookup(ctx context.Context, accessToken string, ids []string) ([]linkedInOrganization, error) {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		fmt.Sprintf("%s/rest/organizationsLookup?ids=List(%s)", strings.TrimRight(p.cfg.APIBaseURL, "/"), strings.Join(ids, ",")),
		nil,
	)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")
	req.Header.Set("LinkedIn-Version", linkedInRESTVersion)

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("organization lookup status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Results map[string]struct {
			LocalizedName string `json:"localizedName"`
			Name          struct {
				Localized map[string]string `json:"localized"`
			} `json:"name"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	organizations := make([]linkedInOrganization, 0, len(ids))
	for _, id := range ids {
		item, ok := out.Results[strings.TrimSpace(id)]
		if !ok {
			organizations = append(organizations, linkedInOrganization{ID: strings.TrimSpace(id)})
			continue
		}
		name := strings.TrimSpace(item.LocalizedName)
		if name == "" {
			for _, localized := range item.Name.Localized {
				if strings.TrimSpace(localized) != "" {
					name = strings.TrimSpace(localized)
					break
				}
			}
		}
		organizations = append(organizations, linkedInOrganization{
			ID:   strings.TrimSpace(id),
			Name: name,
		})
	}
	return organizations, nil
}

func linkedInRoleCanPublishOrganization(role string) bool {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "ADMINISTRATOR", "DIRECT_SPONSORED_CONTENT_POSTER", "CONTENT_ADMIN", "CONTENT_ADMINISTRATOR":
		return true
	default:
		return false
	}
}

func linkedInScopeIncludesOrganizationAccess(scope string) bool {
	for _, item := range linkedInScopeValues(scope) {
		switch strings.TrimSpace(item) {
		case "rw_organization_admin", "w_organization_social", "r_organization_social", "r_organization_admin":
			return true
		}
	}
	return false
}

func linkedInOAuthScope(accountKind domain.AccountKind) string {
	if domain.NormalizeAccountKind(domain.PlatformLinkedIn, accountKind) == domain.AccountKindOrganization {
		return linkedInOrganizationOAuthScope
	}
	return linkedInPersonalOAuthScope
}

func linkedInScopeValues(scope string) []string {
	return strings.FieldsFunc(strings.TrimSpace(scope), func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

func linkedInOrganizationID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	idx := strings.LastIndex(raw, ":")
	if idx < 0 || idx == len(raw)-1 {
		return raw
	}
	return strings.TrimSpace(raw[idx+1:])
}

func linkedinActorURN(account domain.SocialAccount) string {
	externalID := strings.TrimSpace(account.ExternalAccountID)
	if externalID == "" {
		return ""
	}
	switch domain.NormalizeAccountKind(account.Platform, account.AccountKind) {
	case domain.AccountKindOrganization:
		return "urn:li:organization:" + externalID
	default:
		return "urn:li:person:" + externalID
	}
}
