package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type GalleryTag struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type GalleryReplica struct {
	BucketID       int        `json:"bucket_id"`
	BucketName     string     `json:"bucket_name"`
	BucketType     string     `json:"bucket_type"`
	BucketDisabled bool       `json:"bucket_disabled"`
	Status         string     `json:"status"`
	URL            string     `json:"url,omitempty"`
	Thumbnail      string     `json:"thumbnail,omitempty"`
	RetryCount     int        `json:"retry_count"`
	UpdatedAt      time.Time  `json:"updated_at"`
	SyncedAt       *time.Time `json:"synced_at,omitempty"`
}

type GalleryImage struct {
	ID              int              `json:"id"`
	Deleting        bool             `json:"deleting"`
	URL             string           `json:"url"`
	Thumbnail       string           `json:"thumbnail"`
	Filename        string           `json:"filename"`
	FileSize        int64            `json:"file_size"`
	MimeType        string           `json:"mimeType"`
	Width           int              `json:"width"`
	Height          int              `json:"height"`
	Storage         string           `json:"storage"`
	BucketID        int              `json:"bucket_id"`
	AccessBucketID  int              `json:"access_bucket_id"`
	FolderID        int              `json:"folder_id"`
	UserID          int              `json:"user_id"`
	UploaderName    string           `json:"uploader_name"`
	UploaderRole    int              `json:"uploader_role"`
	MD5             string           `json:"md5"`
	UUID            string           `json:"uuid"`
	CreatedAt       time.Time        `json:"created_at"`
	Tags            []GalleryTag     `json:"tags"`
	StorageStatuses []GalleryReplica `json:"storage_statuses"`
}

type GalleryFilter struct {
	OwnerID   *int
	OwnerUUID string
	FolderID  *int
	BucketID  int
	Role      int
	Deleting  *bool
	TagIDs    []int
	Untagged  bool
	Search    string
	SortBy    string
	Ascending bool
	Limit     int
	Offset    int
}

type GalleryFolder struct {
	ID          int       `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	ImageCount  int       `json:"image_count"`
	Deleting    bool      `json:"deleting"`
	CreatedAt   time.Time `json:"created_at"`
}

type GalleryFolderList struct {
	Folders      []GalleryFolder `json:"folders"`
	Total        int             `json:"total"`
	UnfiledCount int             `json:"unfiled_count"`
}

type GalleryFolderInput struct {
	Name        string
	NameKey     string
	Description *string
}

type GalleryFolderError struct {
	Code string
	Err  error
}

func (e *GalleryFolderError) Error() string { return e.Err.Error() }
func (e *GalleryFolderError) Unwrap() error { return e.Err }

func FolderError(kind domain.Kind, code, message string, cause error) error {
	return &GalleryFolderError{Code: code, Err: domain.Wrap(kind, message, cause)}
}

type GalleryImageAccess func(ownerID int, ownerUUID string) bool

type GalleryRepository interface {
	ListImages(context.Context, GalleryFilter) ([]GalleryImage, int, error)
	GetImage(context.Context, int, GalleryImageAccess) (GalleryImage, error)
	ListFolders(context.Context, int) (GalleryFolderList, error)
	FindFolder(context.Context, int, int) (GalleryFolder, error)
	WriteFolder(context.Context, int, int, GalleryFolderInput) (GalleryFolder, error)
	RemoveFolder(context.Context, int, int) error
	BeginFolderDeletion(context.Context, int, int, string) (imageIDs []int, deleted bool, err error)
	FinishFolderDeletion(context.Context, int, int) (int, error)
	MoveImages(context.Context, int, []int, int) (int, error)
	ListTags(context.Context) ([]GalleryTag, error)
	WriteTag(context.Context, int, string) (GalleryTag, error)
	DeleteTag(context.Context, int) error
	UpdateImageTags(context.Context, []int, int, bool, bool, GalleryImageAccess) error
}
