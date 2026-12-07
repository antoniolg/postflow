package api

import (
	"time"

	notificationsapp "github.com/antoniolg/postflow/internal/application/notifications"
	"github.com/antoniolg/postflow/internal/domain"
)

type settingsAccountItem struct {
	ID          string
	DisplayName string
	Platform    domain.Platform
	AccountKind domain.AccountKind
	AccountMeta string
	XPremium    bool
	AuthMethod  domain.AuthMethod
	Status      domain.AccountStatus
	StatusClass string
	StatusLabel string
	LastError   string
}

type oauthPendingSelectionItem struct {
	Key             string
	DisplayName     string
	AccountMeta     string
	DefaultSelected bool
}

type oauthPendingSelectionView struct {
	ID       string
	Platform domain.Platform
	Count    int
	Items    []oauthPendingSelectionItem
}

type calendarEvent struct {
	TimeLabel     string
	StatusClass   string
	StatusLabel   string
	StatusKey     string
	TextPreview   string
	ThreadLabel   string
	RefKind       string
	RefBadge      string
	RefTooltip    string
	Platform      domain.Platform
	Platforms     []domain.Platform
	PostCount     int
	MultiPlatform bool
}

type dayDetailItem struct {
	PostID      string
	Editable    bool
	Deletable   bool
	TimeLabel   string
	StatusClass string
	StatusLabel string
	StatusKey   string
	Text        string
	ThreadLabel string
	Platform    domain.Platform
	MediaCount  int
}

type failedQueueItem struct {
	DeadLetterID     string
	PostID           string
	Text             string
	Platform         domain.Platform
	MediaCount       int
	Attempts         int
	MaxAttempts      int
	LastError        string
	FailedAtLabel    string
	ScheduledAtLabel string
}

type publicationStepPreview struct {
	Position   int
	Text       string
	MediaCount int
}

type publicationNetworkTarget struct {
	Platform     domain.Platform
	AccountID    string
	AccountLabel string
	RootPostID   string
	PublishedURL string
}

type publicationPlatformLink struct {
	Platform    domain.Platform
	TargetCount int
	LinkTargets []publicationNetworkTarget
}

type publicationReferenceView struct {
	Kind             string
	BadgeLabel       string
	ShortBadge       string
	ActionLabel      string
	TargetPostID     string
	TargetPlatform   domain.Platform
	TargetAccount    string
	TargetText       string
	TargetStatus     string
	TargetStatusText string
	TargetStatusTone string
	TargetURL        string
}

type createReferenceCandidate struct {
	ID             string `json:"id"`
	AccountID      string `json:"account_id"`
	AccountLabel   string `json:"account_label"`
	Platform       string `json:"platform"`
	Status         string `json:"status"`
	StatusText     string `json:"status_text"`
	ScheduledAt    string `json:"scheduled_at,omitempty"`
	ScheduledLabel string `json:"scheduled_label,omitempty"`
	TextPreview    string `json:"text_preview"`
	PublishedURL   string `json:"published_url,omitempty"`
}

type publicationGroupItem struct {
	PrimaryPostID    string
	PostIDs          []string
	EditPostIDs      []string
	PrimaryPlatform  domain.Platform
	MultiPlatform    bool
	Platforms        []domain.Platform
	AccountIDs       []string
	AccountLabel     string
	ShowAccountLabel bool
	PostCount        int
	ScheduledAt      time.Time
	ScheduledAtLabel string
	Text             string
	ThreadLabel      string
	StepCount        int
	ProgressLabel    string
	FollowUpSteps    []publicationStepPreview
	MediaCount       int
	StatusKey        string
	ReplyToPostID    string
	QuotePostID      string
	Reference        *publicationReferenceView
	DeadLetterIDs    []string
	DeadLetterIDsCSV string
	Attempts         int
	MaxAttempts      int
	FailedAtLabel    string
	LastError        string
	EditURL          string
	PublishedLinks   []publicationPlatformLink
}

type calendarDay struct {
	DateKey        string
	DayNumber      int
	InCurrentMonth bool
	IsToday        bool
	IsSelected     bool
	EventCount     int
	Events         []calendarEvent
}

type createMediaAttachment struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Mime       string `json:"mime"`
	PreviewURL string `json:"previewUrl"`
}

type createThreadSegment struct {
	Text  string                  `json:"text"`
	Media []createMediaAttachment `json:"media"`
}

type pageData struct {
	Lang                        string
	View                        string
	ActiveNavView               string
	UITimezone                  string
	TimezoneConfigured          bool
	AppVersion                  string
	MCPURL                      string
	MCPAuthHint                 string
	MCPConfigJSON               string
	MCPClaudeCommand            string
	MCPCodexCommand             string
	MCPCodexConfigTOML          string
	Items                       []domain.Post
	Publications                []domain.Post
	PublicationGroups           []publicationGroupItem
	PublicationScheduledGroups  []publicationGroupItem
	PublicationPublishingGroups []publicationGroupItem
	Drafts                      []domain.Post
	DraftGroups                 []publicationGroupItem
	FailedItems                 []failedQueueItem
	FailedGroups                []publicationGroupItem
	CurrentViewURL              string
	CreateViewURL               string
	ReturnTo                    string
	BackURL                     string
	Accounts                    []domain.SocialAccount
	EditingPost                 *domain.Post
	CreateInitialMedia          []createMediaAttachment
	CreateInitialSegments       []createThreadSegment
	CreateAccountID             string
	CreateAccountIDs            []string
	EditPostIDs                 []string
	DuplicatePlatforms          map[domain.Platform]bool
	CreateReplyToPostID         string
	CreateQuotePostID           string
	CreateClearReference        bool
	CreateHadReference          bool
	CreateReferenceCandidates   []createReferenceCandidate
	CreateInitialReference      *publicationReferenceView
	CreateText                  string
	CreateScheduledLocal        string
	CreateError                 string
	CreateSuccess               string
	FailedError                 string
	FailedSuccess               string
	SettingsError               string
	SettingsSuccess             string
	SMTPError                   string
	SMTPSuccess                 string
	SMTPConfig                  notificationsapp.SMTPConfigView
	AccountsError               string
	AccountsSuccess             string
	OAuthPendingSelection       *oauthPendingSelectionView
	MediaError                  string
	MediaSuccess                string
	TotalAccountCount           int
	ConnectedAccountCount       int
	ScheduledCount              int
	PublicationsWindowDays      int
	DraftCount                  int
	FailedCount                 int
	SettingsAccounts            []settingsAccountItem
	MediaLibrary                []mediaListItem
	CreateRecentMedia           []mediaListItem
	MediaInUseCount             int
	MediaTotalSizeLabel         string
	NextRunLabel                string
	CalendarMonthLabel          string
	WeekdayLabels               []string
	CalendarWeeks               [][]calendarDay
	PrevMonthParam              string
	NextMonthParam              string
	CurrentMonthParam           string
	TodayMonthParam             string
	TodayDayKey                 string
	SelectedDayKey              string
	SelectedDayLabel            string
	SelectedDayItems            []dayDetailItem
	SelectedDayPendingItems     []dayDetailItem
	SelectedDayPublishedItems   []dayDetailItem
	SelectedDayPendingGroups    []publicationGroupItem
	SelectedDayPublishingGroups []publicationGroupItem
	SelectedDayPublishedGroups  []publicationGroupItem
	SelectedDayFailedGroups     []publicationGroupItem
	SelectedDayPendingCount     int
	SelectedDayPublishingCount  int
	SelectedDayPublishedCount   int
	SelectedDayFailedCount      int
	SelectedDayOpenCount        int
	DatePickerMonthNames        []string
	DatePickerWeekdayNames      []string
}
