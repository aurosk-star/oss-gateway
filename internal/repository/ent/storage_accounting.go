package ent

import (
	"context"
	"errors"

	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/directuploadtask"
	"oneimg/ent/imagereplica"
	"oneimg/ent/localupload"
	"oneimg/ent/privatefile"
	"oneimg/ent/replicatask"
	"oneimg/ent/s3multipartblob"
	"oneimg/ent/storagebucket"
	"oneimg/internal/domain"
)

// ReconcileStorageAccounting repairs counters from the committed ledger.
// Every writer takes the bucket row lock before changing either counter.
func ReconcileStorageAccounting(ctx context.Context, client *generated.Client) error {
	ids, err := client.StorageBucket.Query().IDs(ctx)
	if err != nil {
		return mapEntError(err)
	}
	var result error
	for _, id := range ids {
		if ctx.Err() != nil {
			return errors.Join(result, ctx.Err())
		}
		result = errors.Join(result, reconcileBucket(ctx, client, id))
	}
	return result
}

func reconcileBucket(ctx context.Context, client *generated.Client, id int) error {
	tx, err := client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(id)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return mapEntError(err)
	}

	var totals []struct {
		Original  int64
		Thumbnail int64
	}
	err = tx.ImageReplica.Query().Where(imagereplica.BucketIDEQ(id),
		imagereplica.StatusIn(domain.ReplicaSuccess, domain.ReplicaDeleting)).
		Aggregate(sumStorageBytes(imagereplica.FieldFileSize, "original"),
			sumStorageBytes(imagereplica.FieldThumbnailSize, "thumbnail")).Scan(ctx, &totals)
	if err != nil {
		return mapEntError(err)
	}
	var directTotals []int64
	err = tx.DirectUploadTask.Query().Where(directuploadtask.BucketIDEQ(id)).
		Aggregate(sumStorageBytes(directuploadtask.FieldReservedBytes, "total")).Scan(ctx, &directTotals)
	if err != nil {
		return mapEntError(err)
	}
	journals, err := tx.ReplicaTask.Query().Where(replicatask.BucketIDEQ(id), replicatask.OperationEQ(domain.ReplicaTaskCleanup)).
		Select(replicatask.FieldCleanupArtifacts).All(ctx)
	if err != nil {
		return mapEntError(err)
	}
	var pending []struct {
		Original  int64
		Thumbnail int64
	}
	err = tx.LocalUpload.Query().Where(localupload.BucketIDEQ(id)).
		Aggregate(sumStorageBytes(localupload.FieldOriginalBytes, "original"),
			sumStorageBytes(localupload.FieldThumbnailBytes, "thumbnail")).Scan(ctx, &pending)
	if err != nil {
		return mapEntError(err)
	}
	var fileUsage, fileReserved []int64
	for _, entry := range []struct {
		statuses []privatefile.Status
		target   *[]int64
	}{
		{[]privatefile.Status{privatefile.StatusReady, privatefile.StatusDeleting}, &fileUsage},
		{[]privatefile.Status{privatefile.StatusPending}, &fileReserved},
	} {
		err := tx.PrivateFile.Query().Where(privatefile.BucketIDEQ(id), privatefile.StatusIn(entry.statuses...)).
			Aggregate(sumStorageBytes(privatefile.FieldStoredSize, "total")).Scan(ctx, entry.target)
		if err != nil {
			return mapEntError(err)
		}
	}
	reserved := directTotals[0] + pending[0].Original + pending[0].Thumbnail + fileReserved[0]
	if id == domain.LocalBucketID {
		var staging []int64
		if err := tx.S3MultipartBlob.Query().Aggregate(sumStorageBytes(s3multipartblob.FieldStoredSize, "total")).Scan(ctx, &staging); err != nil {
			return mapEntError(err)
		}
		reserved += staging[0]
	}
	for _, journal := range journals {
		reserved += cleanupReservation(journal.CleanupArtifacts)
	}
	usage := totals[0].Original + totals[0].Thumbnail + fileUsage[0]
	if usage != bucket.Usage || reserved != bucket.Reserved {
		if err := tx.StorageBucket.UpdateOne(bucket).SetUsage(usage).SetReserved(reserved).Exec(ctx); err != nil {
			return mapEntError(err)
		}
	}
	return mapEntError(tx.Commit())
}

func sumStorageBytes(field, alias string) generated.AggregateFunc {
	return func(selector *entsql.Selector) string {
		return entsql.As("COALESCE("+entsql.Sum(selector.C(field))+", 0)", alias)
	}
}
