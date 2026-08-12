package exprbuilder

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	voUnixTime "github.com/pipewave-dev/go-pkg/core/domain/value-object/unixtime"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
	"github.com/samber/lo"
)

// DeviceCreator writes device registrations.
type DeviceCreator struct {
	ConfigStore configprovider.ConfigStore
}

type UpsertParams struct {
	Token    string
	UserID   string
	Platform string
	Now      time.Time
}

// Upsert registers a token, creating the row if absent and overwriting UserID
// and Platform if it already exists.
//
// Overwriting UserID is required for correctness, not a convenience: a shared
// browser that logs out and back in as someone else re-registers the same FCM
// token, and the row must change owner or the new user receives the previous
// user's notifications.
//
// UpdateItem with if_not_exists on CreatedAt is used rather than PutItem so
// that CreatedAt keeps its original value across re-registrations, matching
// the Postgres implementation's `ON CONFLICT (token) DO UPDATE SET user_id,
// platform, last_seen_at` — which leaves created_at untouched. A plain PutItem
// would reset CreatedAt on every heartbeat-style re-registration and destroy
// the "how long has this device been known" signal.
func (creator *DeviceCreator) Upsert(ctx context.Context, ddbClient *dynamodb.Client, params UpsertParams) (aErr aerror.AError) {
	nowMilli := voUnixTime.UnixMilliTime(params.Now)

	key, err := tokenKey(params.Token)
	if err != nil {
		return aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
	}

	update := expression.
		Set(expression.Name(FieldUserID), expression.Value(params.UserID)).
		Set(expression.Name(FieldPlatform), expression.Value(params.Platform)).
		Set(expression.Name(FieldLastSeenAt), expression.Value(nowMilli)).
		Set(expression.Name(FieldCreatedAt), expression.IfNotExists(expression.Name(FieldCreatedAt), expression.Value(nowMilli)))

	expr, errB := expression.NewBuilder().WithUpdate(update).Build()
	if errB != nil {
		return aerror.New(ctx, aerror.ErrUnexpectedDynamoDB,
			fmt.Errorf("DeviceCreator.Upsert build expression: %w", errB))
	}

	//nolint:exhaustruct
	updateItemParams := &dynamodb.UpdateItemInput{
		TableName:                 lo.ToPtr(creator.ConfigStore.Env().DynamoDB.Tables.Device),
		Key:                       key,
		UpdateExpression:          expr.Update(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	}

	_, err = ddbClient.UpdateItem(ctx, updateItemParams)
	if err != nil {
		return aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
	}

	return nil
}
