package domain

import "time"

type LocalImage struct {
	ID, OwnerID, BucketID, FolderID int
	Width, Height                   int
	SyncTargets                     int
	StorageType                     string
	Filename, MIME, ThumbnailMIME   string
	Key, ThumbnailKey               string
	URL, ThumbnailURL               string
	MD5, OwnerName                  string
	Size, ThumbnailSize             int64
	CreatedAt                       time.Time
	Deleting                        bool
}

type LocalImageDeletion struct {
	Image                             LocalImage
	ReplicaID                         int
	RemoteCanonical                   bool
	OriginalDeleted, ThumbnailDeleted bool
}

type LocalBucket struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Disabled bool   `json:"disabled"`
}

const LocalBucketID = 1
