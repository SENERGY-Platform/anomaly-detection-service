/*
 * Copyright 2025 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package anomalystore

import (
	"context"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type Anomaly struct {
	Handler       string `json:"handler" bson:"handler"`
	Device        string `json:"device" bson:"device"`
	Service       string `json:"service" bson:"service"`
	Description   string `json:"description" bson:"description"`
	UnixTimestamp int64  `json:"unix_timestamp" bson:"unix_timestamp"`
}

var AnomalyBson = getBsonFieldObject[Anomaly]()

func (this *Mongo) anomalyCollection() *mongo.Collection {
	return this.client.Database(this.config.MongoDatabase).Collection(this.config.MongoAnomalyCollection)
}

func (this *Mongo) StoreAnomaly(handlerName string, deviceId string, serviceId string, desc string, timestamp int64) error {
	_, err := this.anomalyCollection().InsertOne(getTimeoutContext(), Anomaly{
		Handler:       handlerName,
		Device:        deviceId,
		Service:       serviceId,
		Description:   desc,
		UnixTimestamp: timestamp,
	})
	if err != nil {
		return err
	}
	return nil
}

// anomalyUnixTimestampField is the bson name of Anomaly.UnixTimestamp.
//
// AnomalyBson cannot carry it: getBsonFieldObject stores each field's bson name in the field
// itself, which works for strings only.
var anomalyUnixTimestampField = bsonFieldName[Anomaly]("UnixTimestamp")

// anomalySort reads newest first. Device and _id only break ties, so rows sharing a timestamp
// keep a fixed order and a page boundary cannot fall inside a tie group at random.
//
// That holds within one snapshot of the collection. This service keeps storing anomalies from
// Kafka and a new one takes position 0, so a row can still repeat across two page requests. A
// caller that has to see every row exactly once pins the window with from and to.
var anomalySort = bson.D{
	{Key: anomalyUnixTimestampField, Value: -1},
	{Key: AnomalyBson.Device, Value: 1},
	{Key: "_id", Value: 1},
}

func init() {
	CreateCollections = append(CreateCollections, func(db *Mongo) error {
		// The index mirrors anomalySort so a read walks it in order. A device-leading index
		// cannot serve this sort: measured on mongo 4.1, it sorted all 50000 matching rows to
		// return one page of 100 and exceeded the 32 MB sort limit at a large offset.
		_, err := db.anomalyCollection().Indexes().CreateOne(getTimeoutContext(), mongo.IndexModel{
			Keys: bson.D{
				{Key: anomalyUnixTimestampField, Value: -1},
				{Key: AnomalyBson.Device, Value: 1},
				{Key: "_id", Value: 1},
			},
			Options: options.Index().SetName("unix_timestamp_device_id"),
		})
		return err
	})
}

// AnomalyFilter selects stored anomalies.
//
// DeviceIds distinguishes "no restriction" (nil) from "restricted to nothing" (non-nil and
// empty). A caller that may read no device at all must get an empty result, so losing that
// distinction would hand it every customer's anomalies.
type AnomalyFilter struct {
	DeviceIds *[]string
	Handlers  []string
	From      *int64 // unix seconds, inclusive
	To        *int64 // unix seconds, exclusive
	Limit     int64  // 0 means no limit
	Offset    int64
}

func anomalyQuery(filter AnomalyFilter) bson.M {
	query := bson.M{}
	if filter.DeviceIds != nil {
		ids := *filter.DeviceIds
		if ids == nil {
			// a nil slice is encoded as bson null, and $in: null matches missing fields
			ids = []string{}
		}
		query[AnomalyBson.Device] = bson.M{"$in": ids}
	}
	if len(filter.Handlers) > 0 {
		query[AnomalyBson.Handler] = bson.M{"$in": filter.Handlers}
	}
	timeRange := bson.M{}
	if filter.From != nil {
		timeRange["$gte"] = *filter.From
	}
	if filter.To != nil {
		timeRange["$lt"] = *filter.To
	}
	if len(timeRange) > 0 {
		query[anomalyUnixTimestampField] = timeRange
	}
	return query
}

// ListAnomalies returns the matching anomalies and, in total, how many match before Limit and
// Offset are applied.
func (this *Mongo) ListAnomalies(ctx context.Context, filter AnomalyFilter) (result []Anomaly, total int64, err error) {
	result = []Anomaly{}
	if ctx == nil {
		ctx = getTimeoutContext()
	}
	query := anomalyQuery(filter)
	collection := this.anomalyCollection()
	total, err = collection.CountDocuments(ctx, query)
	if err != nil {
		return result, 0, err
	}
	opt := options.Find().SetSort(anomalySort)
	if filter.Limit > 0 {
		opt.SetLimit(filter.Limit)
	}
	if filter.Offset > 0 {
		opt.SetSkip(filter.Offset)
	}
	cursor, err := collection.Find(ctx, query, opt)
	if err != nil {
		return result, 0, err
	}
	defer cursor.Close(ctx)
	for cursor.Next(ctx) {
		element := Anomaly{}
		if err = cursor.Decode(&element); err != nil {
			return []Anomaly{}, 0, err
		}
		result = append(result, element)
	}
	if err = cursor.Err(); err != nil {
		return []Anomaly{}, 0, err
	}
	return result, total, nil
}
