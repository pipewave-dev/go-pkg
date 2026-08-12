package dynamodb

import (
	"context"

	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/pipewave-dev/go-pkg/pkg/dynamodb"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
)

func New(cfg configprovider.ConfigStore) dynamodb.DynamodbProvider {
	dynamodbPrv := dynamodb.NewDynamoDBProvider(dynamoDBConfig(cfg))
	if err := HandleStartupMigration(context.Background(), cfg, dynamodbPrv, cfg.Env().AutoMigration); err != nil {
		panic(err.Error())
	}
	return dynamodbPrv
}

func GetClient(dnm dynamodb.DynamodbProvider) *ddb.Client {
	return dnm.Client()
}

func dynamoDBConfig(cfg configprovider.ConfigStore) *dynamodb.DynamodbConfig {
	ddbCfg := cfg.Env().DynamoDB
	ddbCfn := dynamodb.DynamodbConfig{
		Region:          ddbCfg.Region,
		Endpoint:        ddbCfg.Endpoint,
		Role:            ddbCfg.Role,
		StaticAccessKey: ddbCfg.StaticAccessKey,
		StaticSecretKey: ddbCfg.StaticSecretKey,
	}
	return &ddbCfn
}

func tablesSchema(cfg configprovider.ConfigStore) []dynamodb.CreateTableParams {
	tables := cfg.Env().DynamoDB.Tables
	return []dynamodb.CreateTableParams{
		// active_connection
		// PK: UserID (S), SK: InstanceID (S)
		// Queries: CountActive by UserID + filter on LastHeartbeat (no GSI needed)
		{
			TableName: tables.ActiveConnection,
			PartitionKey: dynamodb.KeySchema{
				AttributeName: "UserID",
				AttributeType: types.ScalarAttributeTypeS,
			},
			SortKey: &dynamodb.KeySchema{
				AttributeName: "InstanceID",
				AttributeType: types.ScalarAttributeTypeS,
			},
		},
		// devices
		// PK: Token (S) — the FCM registration token, globally unique.
		// GSI-1 DeviceUserIndex: UserID (S) — fanout to a user's devices.
		//
		// Keyed by token, not (UserID, InstanceID): a browser keeps its FCM
		// token across reloads while InstanceID is regenerated each load, so
		// keying by InstanceID would create one row per reload and deliver
		// duplicate notifications.
		{
			TableName: tables.Device,
			PartitionKey: dynamodb.KeySchema{
				AttributeName: "Token",
				AttributeType: types.ScalarAttributeTypeS,
			},
			GSIs: []dynamodb.IndexSchema{
				{
					IndexName: "DeviceUserIndex",
					PartitionKey: dynamodb.KeySchema{
						AttributeName: "UserID",
						AttributeType: types.ScalarAttributeTypeS,
					},
				},
			},
		},
		// user
		// PK: ID (S), no SK
		// Queries: ByID (Query by PK)
		{
			TableName: tables.User,
			PartitionKey: dynamodb.KeySchema{
				AttributeName: "ID",
				AttributeType: types.ScalarAttributeTypeS,
			},
		},
		// pending_message
		// PK: SessionKey (S) — composite: "{userID}:{instanceID}"
		// SK: SendAt (N)     — Unix nano int64, ascending order for GetAll
		// TTL: TTL           — same duration as MessageHub.TTL (temp-disconnect window)
		{
			TableName: tables.PendingMessage,
			PartitionKey: dynamodb.KeySchema{
				AttributeName: "SessionKey",
				AttributeType: types.ScalarAttributeTypeS,
			},
			SortKey: &dynamodb.KeySchema{
				AttributeName: "SendAt",
				AttributeType: types.ScalarAttributeTypeN,
			},
		},
	}
}
