package domain

import "time"

const (
	SuperAdminID = 1
	RoleAdmin    = 1
	RoleGuest    = 2
	RoleUser     = 3
)

type User struct {
	ID                int
	Username          string
	PasswordHash      string
	AuthVersion       int
	Role              int
	BucketPermissions []int
	PermissionCodes   []string
	QuotaBytes        *int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

type Principal struct {
	UserID          int
	Username        string
	Role            int
	PermissionCodes []string
	APIToken        bool
}

type Session struct {
	ID        int
	TokenHash string
	UserID    int
	ExpiresAt time.Time
}

type AuthSettings struct {
	MultiStorageSync           bool
	GuestStorageID             int
	DefaultStorageID           int
	DefaultUserQuota           int64
	MaxFileSize                int64
	FileUploadMaxSize          int64
	FileUploadAllowedTypes     string
	MaxUploadFiles             int
	TagMaxLength               int
	RandomImageLimit           int
	RandomGraph                bool
	RandomGraphUserIDs         []int
	RandomGraphTagIDs          []int
	AllowedTypes               string
	DefaultPath                string
	RefererWhiteEnable         bool
	RefererAllowEmpty          bool
	RefererWhiteList           string
	EncryptedStorage           bool
	SaveWebP                   bool
	Thumbnail                  bool
	CompressImage              bool
	Watermark                  ImageWatermark
	Tourist                    bool
	StartRegister              bool
	StartAPI                   bool
	APITokenHash               string
	PowVerify                  bool
	VerifyMethod               string
	TurnstileSiteKey           string
	TurnstileSecretCiphertext  string
	CappowDifficulty           int
	OIDCEnable                 bool
	OIDCIssuer                 string
	OIDCClientID               string
	OIDCClientSecretCiphertext string
	OIDCRedirectURL            string
	OIDCScopes                 []string
	OIDCUsernameClaim          string
	OIDCDisplayName            string
	OIDCAutoProvision          bool
	OIDCSuperAdminUsername     string
	CASEnable                  bool
	CASServerURL               string
	CASServiceURL              string
	CASDisplayName             string
	CASAutoProvision           bool
	CASSuperAdminUsername      string
}

// LoginSettings contains the public settings exposed to unauthenticated
// clients. Provider credentials and other sensitive configuration are omitted.
type LoginSettings struct {
	PowVerify       bool
	Tourist         bool
	StartRegister   bool
	OIDCEnabled     bool
	OIDCDisplayName string
	CASEnabled      bool
	CASDisplayName  string
}
