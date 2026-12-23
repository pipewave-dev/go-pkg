package exprbuilder

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
	"github.com/samber/lo"
)

type DeviceQuerier struct {
	ConfigStore configprovider.ConfigStore
}

type ByUserParams struct {
	UserID string
}

// ByUser lists every device registered to a user.
//
// The main table is keyed by Token, so this has to go through the
// DeviceUserIndex GSI, whose partition key is UserID. The result is paginated:
// a user with many devices can exceed DynamoDB's 1MB page limit, and stopping
// at the first page would silently skip devices — i.e. silently fail to push
// to them.
//
// A user with no devices yields an empty slice, never RecordNotFound: callers
// read that as "nothing to push to", which is a normal state, not a failure.
func (querier *DeviceQuerier) ByUser(ctx context.Context, ddbClient *dynamodb.Client, params ByUserParams) (result []entities.Device, aErr aerror.AError) {
	keyEx := expression.Key(FieldUserID).Equal(expression.Value(params.UserID))
	expr, errB := expression.NewBuilder().WithKeyCondition(keyEx).Build()
	if errB != nil {
		return nil, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB,
			fmt.Errorf("DeviceQuerier.ByUser build expression: %w", errB))
	}

	//nolint:exhaustruct
	queryParams := &dynamodb.QueryInput{
		TableName:                 lo.ToPtr(querier.ConfigStore.Env().DynamoDB.Tables.Device),
		IndexName:                 lo.ToPtr(IndexUserID),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	}

	result = make([]entities.Device, 0)
	paginator := dynamodb.NewQueryPaginator(ddbClient, queryParams)
	for paginator.HasMorePages() {
		output, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, err)
		}

		for _, item := range output.Items {
			device, errM := fromDynamoMap(item)
			if errM != nil {
				return nil, aerror.New(ctx, aerror.ErrUnexpectedDynamoDB, errM)
			}
			result = append(result, *device)
		}
	}

	return result, nil
}
