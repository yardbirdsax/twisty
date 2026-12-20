package routelink

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// ownerHashIndex is the table's secondary index on (owner, content_hash).
const ownerHashIndex = "owner-content-hash"

// DynamoTable is Table backed by a DynamoDB table keyed by id.
type DynamoTable struct {
	client *dynamodb.Client
	table  string
}

func NewDynamoTable(client *dynamodb.Client, table string) *DynamoTable {
	return &DynamoTable{client: client, table: table}
}

func (t *DynamoTable) GetByID(id string) (*Record, error) {
	out, err := t.client.GetItem(context.Background(), &dynamodb.GetItemInput{
		TableName: aws.String(t.table),
		Key:       map[string]types.AttributeValue{"id": &types.AttributeValueMemberS{Value: id}},
	})
	if err != nil || out.Item == nil {
		return nil, err
	}
	return fromItem(out.Item)
}

func (t *DynamoTable) GetByOwnerHash(owner, contentHash string) (*Record, error) {
	out, err := t.client.Query(context.Background(), &dynamodb.QueryInput{
		TableName:                aws.String(t.table),
		IndexName:                aws.String(ownerHashIndex),
		KeyConditionExpression:   aws.String("#o = :o AND content_hash = :h"),
		ExpressionAttributeNames: map[string]string{"#o": "owner"},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":o": &types.AttributeValueMemberS{Value: owner},
			":h": &types.AttributeValueMemberS{Value: contentHash},
		},
		Limit: aws.Int32(1),
	})
	if err != nil || len(out.Items) == 0 {
		return nil, err
	}
	return fromItem(out.Items[0])
}

// Put never overwrites an existing ID.
func (t *DynamoTable) Put(r Record) error {
	_, err := t.client.PutItem(context.Background(), &dynamodb.PutItemInput{
		TableName: aws.String(t.table),
		Item: map[string]types.AttributeValue{
			"id":           &types.AttributeValueMemberS{Value: r.ID},
			"owner":        &types.AttributeValueMemberS{Value: r.Owner},
			"content_hash": &types.AttributeValueMemberS{Value: r.ContentHash},
			"kind":         &types.AttributeValueMemberS{Value: r.Kind},
			"created_at":   &types.AttributeValueMemberS{Value: r.CreatedAt.Format(time.RFC3339)},
		},
		ConditionExpression: aws.String("attribute_not_exists(id)"),
	})
	return err
}

func fromItem(item map[string]types.AttributeValue) (*Record, error) {
	s := func(k string) string {
		v, _ := item[k].(*types.AttributeValueMemberS)
		if v == nil {
			return ""
		}
		return v.Value
	}
	created, err := time.Parse(time.RFC3339, s("created_at"))
	if err != nil {
		return nil, err
	}
	return &Record{ID: s("id"), Owner: s("owner"), ContentHash: s("content_hash"), Kind: s("kind"), CreatedAt: created}, nil
}
