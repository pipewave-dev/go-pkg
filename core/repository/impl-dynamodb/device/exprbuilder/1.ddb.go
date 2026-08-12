package exprbuilder

import (
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	voUnixTime "github.com/pipewave-dev/go-pkg/core/domain/value-object/unixtime"
)

// Field names. These must match the attribute names actually written by
// ddbDevice below — i.e. the `dynamodbav` tag when one is present, not the Go
// field name — or expression builders referencing them would target an
// attribute that was never written. ddbDevice deliberately carries no tags so
// the two stay trivially in sync, and so the attribute names match the table
// and GSI key schema declared in provider/dynamodb/client.go.
const (
	FieldToken      = "Token"
	FieldUserID     = "UserID"
	FieldPlatform   = "Platform"
	FieldCreatedAt  = "CreatedAt"
	FieldLastSeenAt = "LastSeenAt"

	// IndexUserID is the GSI that fans a user out to their devices. The main
	// table is keyed by Token (globally unique), so a user's devices can only
	// be listed through this index.
	IndexUserID = "DeviceUserIndex"
)

type ddbDevice struct {
	Token string // PartitionKey — the FCM registration token

	UserID   string // GSI DeviceUserIndex PartitionKey
	Platform string

	CreatedAt  voUnixTime.UnixMilliTime
	LastSeenAt voUnixTime.UnixMilliTime
}

func (e *ddbDevice) toEntity() *entities.Device {
	return &entities.Device{
		Token:      e.Token,
		UserID:     e.UserID,
		Platform:   e.Platform,
		CreatedAt:  time.Time(e.CreatedAt),
		LastSeenAt: time.Time(e.LastSeenAt),
	}
}

func fromDynamoMap(item map[string]types.AttributeValue) (e *entities.Device, err error) {
	ddbItem := &ddbDevice{}
	err = attributevalue.UnmarshalMap(item, ddbItem)
	if err != nil {
		return nil, err
	}

	result := ddbItem.toEntity()
	return result, nil
}

// tokenKey builds the primary key map for a single device row.
func tokenKey(token string) (map[string]types.AttributeValue, error) {
	return attributevalue.MarshalMap(struct{ Token string }{Token: token})
}
