package domain

import "time"

const (
	DefaultFileUploadMaxSize = 64 << 20
	MaxFileUploadSize        = 128 << 20
	DefaultFileUploadTypes   = "application/pdf,application/zip,video/*"

	FilePending  = "pending"
	FileReady    = "ready"
	FileDeleting = "deleting"
)

type PrivateFile struct {
	ID           int                  `json:"id"`
	BucketID     int                  `json:"bucket_id"`
	Filename     string               `json:"filename"`
	MIME         string               `json:"mime_type"`
	Size         int64                `json:"file_size"`
	CreatedAt    time.Time            `json:"created_at"`
	S3Bucket     string               `json:"s3_bucket,omitempty"`
	S3Key        string               `json:"s3_key,omitempty"`
	Key          string               `json:"-"`
	StoredSize   int64                `json:"-"`
	Status       string               `json:"-"`
	StorageParts []PrivateStoragePart `json:"-"`
}

type PrivateStoragePart struct {
	Key       string            `json:"key"`
	Size      int64             `json:"size"`
	Metadata  map[string]string `json:"metadata"`
	CreatedAt time.Time         `json:"created_at"`
}

type FileShare struct {
	ID        int       `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	URL       string    `json:"url,omitempty"`
}

func (p Principal) CanUploadFile() bool {
	return p.CanManage() && (p.Role == RoleAdmin || p.CanManagePermission(PermissionFileUpload))
}

func SupportsPrivateFiles(bucketType string) bool {
	switch bucketType {
	case "default", "s3", "r2", "webdav", "ftp", "telegram":
		return true
	default:
		return false
	}
}
