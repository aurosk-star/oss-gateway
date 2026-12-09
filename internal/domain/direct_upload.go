package domain

import "time"

// DirectUploadTask is the storage-independent state of a browser direct upload.
type DirectUploadTask struct {
	ID                                    string
	ClientID                              string
	UserID, BucketID                      int
	ImageID, FolderID                     int
	APIToken                              bool
	Tags                                  []string
	CleanupArtifacts                      map[string]int64
	URL, Thumbnail                        string
	Status, ObjectKey, Filename, MimeType string
	DeclaredSize, ReservedBytes           int64
	Checksum, ProviderUploadID, UploadURL string
	ExpiresAt                             time.Time
	Attempts                              int
	LeaseToken                            string
	LeaseUntil                            *time.Time
	ErrorCode                             string
	Retryable                             bool
	CreatedAt, UpdatedAt                  time.Time
}
