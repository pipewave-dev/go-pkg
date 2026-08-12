package exprbuilder

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	pkgdynamodb "github.com/pipewave-dev/go-pkg/pkg/dynamodb"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
	repohelper "github.com/pipewave-dev/go-pkg/shared/utils/repo-helper"
	"github.com/samber/lo"
)

// DeviceDeleter removes device registrations.
type DeviceDeleter struct {
	ConfigStore configprovider.ConfigStore
}

type DeleteParams struct {
	UserID string
	Token  string
}

// Delete removes one token owned by UserID.
//
// A condition expression pins the delete to rows whose UserID attribute
// matches the caller — otherwise any authenticated user could delete another
// user's device by token alone. DynamoDB reports a condition mismatch as
// ConditionalCheckFailedException, which is treated as a no-op success below:
// deleting a token that is already gone, or that belongs to someone else,
// must not be an error, because reaping a token FCM reported as dead races
// with the client unregistering it itself, and a client retry after a
// dropped response must see the same idempotent outcome.
func (deleter *DeviceDeleter) Delete(ctx context.Context, ddbClient *dynamodb.Client, params DeleteParams) (aErr aerror.AError) {
	key, err := tokenKey(params.Token)
	if err != nil {
		return aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
	}

	cond := expression.Name(FieldUserID).Equal(expression.Value(params.UserID))
	expr, errB := expression.NewBuilder().WithCondition(cond).Build()
	if errB != nil {
		return aerror.New(ctx, aerror.ErrUnexpectedDynamoDB,
			fmt.Errorf("DeviceDeleter.Delete build expression: %w", errB))
	}

	//nolint:exhaustruct
	deleteParams := &dynamodb.DeleteItemInput{
		TableName:                 lo.ToPtr(deleter.ConfigStore.Env().DynamoDB.Tables.Device),
		Key:                       key,
		ConditionExpression:       expr.Condition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	}

	_, err = ddbClient.DeleteItem(ctx, deleteParams)
	if err != nil {
		if repohelper.IsConditionalCheckFailedException(err) {
			return nil
		}
		return aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
	}

	return nil
}

type DeleteStaleParams struct {
	Before time.Time
}

// DeleteStale removes every device whose LastSeenAt predates Before, and
// returns how many rows were removed.
//
// This is a full table Scan with a filter — DynamoDB cannot range-query
// LastSeenAt, since it is neither a key nor an index key — so it must only run
// from a scheduled sweep, never on a request path.
//
// The scan projects only the Token key rather than whole items: the deletes
// need nothing else, and projecting the full row would multiply the scanned
// bytes (and therefore the read cost) for no benefit.
func (deleter *DeviceDeleter) DeleteStale(
	ctx context.Context,
	ddbProvider pkgdynamodb.DynamodbProvider,
	params DeleteStaleParams,
) (deleted int, aErr aerror.AError) {
	tableName := deleter.ConfigStore.Env().DynamoDB.Tables.Device

	// The AttributeNotExists arm is for cross-backend parity, not paranoia: a
	// DynamoDB filter on a missing attribute never matches, so a row without
	// LastSeenAt would be permanently unreapable here, while in Postgres
	// last_seen_at is NOT NULL (provider/postgres/migrations/002_devices.sql)
	// and therefore always participates in the sweep. Upsert is the only
	// writer today and always sets LastSeenAt, so this is latent — but a
	// backfill, an import, or a partial UpdateItem would otherwise create rows
	// that leak past the sweep on one backend only.
	filterEx := expression.Or(
		expression.Name(FieldLastSeenAt).LessThan(expression.Value(params.Before.UnixMilli())),
		expression.Name(FieldLastSeenAt).AttributeNotExists(),
	)
	expr, errB := expression.NewBuilder().WithFilter(filterEx).Build()
	if errB != nil {
		return 0, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB,
			fmt.Errorf("DeviceDeleter.DeleteStale build expression: %w", errB))
	}

	//nolint:exhaustruct
	scanInput := &dynamodb.ScanInput{
		TableName:                 lo.ToPtr(tableName),
		FilterExpression:          expr.Filter(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		ProjectionExpression:      lo.ToPtr(FieldToken),
	}

	type itemKey struct {
		Token string
	}

	var keys []itemKey
	paginator := dynamodb.NewScanPaginator(ddbProvider.Client(), scanInput)
	for paginator.HasMorePages() {
		output, err := paginator.NextPage(ctx)
		if err != nil {
			return 0, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
		}

		for _, item := range output.Items {
			var key itemKey
			if err = attributevalue.UnmarshalMap(item, &key); err != nil {
				return 0, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
			}
			keys = append(keys, key)
		}
	}

	if len(keys) == 0 {
		return 0, nil
	}

	writeReqs := make([]types.WriteRequest, 0, len(keys))
	for _, key := range keys {
		keyAV, err := attributevalue.MarshalMap(key)
		if err != nil {
			return 0, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB,
				fmt.Errorf("DeviceDeleter.DeleteStale marshal key: %w", err))
		}

		//nolint:exhaustruct
		writeReqs = append(writeReqs, types.WriteRequest{
			DeleteRequest: &types.DeleteRequest{Key: keyAV},
		})
	}

	unprocessedItems, err := ddbProvider.RecursiveBatchWriteItem(ctx, tableName, writeReqs, 2)

	// The count reports rows actually removed, so anything the batch writer
	// gave up on after its retries must not be counted. Reporting the
	// requested total instead would make a partially-failed sweep look clean
	// to whoever schedules it.
	//
	// It is computed before the error check, not after, because
	// RecursiveBatchWriteItem returns unprocessedItems *alongside* a non-nil
	// error: it chunks into batches of 25 and joins per-chunk errors, so when
	// one chunk fails the other chunks were genuinely deleted. Returning 0 in
	// the error branch would be the mirror of the bug above — a mostly
	// successful sweep reported as having done nothing.
	deleted = len(keys) - len(unprocessedItems)
	if err != nil {
		return deleted, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
	}
	if len(unprocessedItems) > 0 {
		return deleted, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB,
			fmt.Errorf("failed to delete %d stale devices", len(unprocessedItems)))
	}

	return deleted, nil
}
