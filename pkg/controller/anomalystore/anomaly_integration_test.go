/*
 * Copyright 2026 InfAI (CC SES)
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
	"reflect"
	"sync"
	"testing"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/tests/docker"
	"go.mongodb.org/mongo-driver/bson"
)

// The order these are stored in is the order of their _id, which is the last sort key.
var listTestAnomalies = []Anomaly{
	{Handler: "h1", Device: "d1", Service: "s1", Description: "a", UnixTimestamp: 100},
	{Handler: "h2", Device: "d1", Service: "s1", Description: "b", UnixTimestamp: 100},
	{Handler: "h1", Device: "d2", Service: "s1", Description: "c", UnixTimestamp: 100},
	{Handler: "h1", Device: "d1", Service: "s1", Description: "d", UnixTimestamp: 200},
	{Handler: "h2", Device: "d3", Service: "s1", Description: "e", UnixTimestamp: 300},
	{Handler: "h1", Device: "d2", Service: "s1", Description: "f", UnixTimestamp: 50},
}

func listTestStore(t *testing.T) *Mongo {
	t.Helper()
	wg := &sync.WaitGroup{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	// the mapped host port, not the container ip: a rootless docker host cannot route to it
	mongoPort, _, err := docker.MongoDB(ctx, wg)
	if err != nil {
		t.Fatal(err)
	}
	db, err := New(configuration.Config{
		MongoUrl:               "mongodb://localhost:" + mongoPort,
		MongoDatabase:          "anomaly_detection_list_test",
		MongoAnomalyCollection: "anomalies",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Disconnect)
	for _, a := range listTestAnomalies {
		if err := db.StoreAnomaly(a.Handler, a.Device, a.Service, a.Description, a.UnixTimestamp); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func descriptions(list []Anomaly) []string {
	result := []string{}
	for _, a := range list {
		result = append(result, a.Description)
	}
	return result
}

func ptr[T any](v T) *T {
	return &v
}

func TestListAnomalies(t *testing.T) {
	db := listTestStore(t)

	var nilSlice []string
	cases := map[string]struct {
		filter      AnomalyFilter
		expect      []string
		expectTotal int64
	}{
		"no filter returns everything, newest first": {
			filter:      AnomalyFilter{},
			expect:      []string{"e", "d", "a", "b", "c", "f"},
			expectTotal: 6,
		},
		// The dangerous case. A caller that may read no device must see nothing, not
		// every customer's anomalies.
		"device restriction set but empty returns nothing": {
			filter:      AnomalyFilter{DeviceIds: &[]string{}},
			expect:      []string{},
			expectTotal: 0,
		},
		"device restriction pointing at a nil slice returns nothing": {
			filter:      AnomalyFilter{DeviceIds: &nilSlice},
			expect:      []string{},
			expectTotal: 0,
		},
		"one device": {
			filter:      AnomalyFilter{DeviceIds: &[]string{"d1"}},
			expect:      []string{"d", "a", "b"},
			expectTotal: 3,
		},
		"two devices": {
			filter:      AnomalyFilter{DeviceIds: &[]string{"d1", "d3"}},
			expect:      []string{"e", "d", "a", "b"},
			expectTotal: 4,
		},
		"unknown device": {
			filter:      AnomalyFilter{DeviceIds: &[]string{"unknown"}},
			expect:      []string{},
			expectTotal: 0,
		},
		"handler": {
			filter:      AnomalyFilter{Handlers: []string{"h2"}},
			expect:      []string{"e", "b"},
			expectTotal: 2,
		},
		"from is inclusive": {
			filter:      AnomalyFilter{From: ptr(int64(100))},
			expect:      []string{"e", "d", "a", "b", "c"},
			expectTotal: 5,
		},
		"to is exclusive": {
			filter:      AnomalyFilter{To: ptr(int64(200))},
			expect:      []string{"a", "b", "c", "f"},
			expectTotal: 4,
		},
		"from and to select one timestamp": {
			filter:      AnomalyFilter{From: ptr(int64(100)), To: ptr(int64(200))},
			expect:      []string{"a", "b", "c"},
			expectTotal: 3,
		},
		"equal from and to select nothing, because to is exclusive": {
			filter:      AnomalyFilter{From: ptr(int64(300)), To: ptr(int64(300))},
			expect:      []string{},
			expectTotal: 0,
		},
		"device and handler": {
			filter:      AnomalyFilter{DeviceIds: &[]string{"d1"}, Handlers: []string{"h1"}},
			expect:      []string{"d", "a"},
			expectTotal: 2,
		},
		"limit does not change the total": {
			filter:      AnomalyFilter{Limit: 2},
			expect:      []string{"e", "d"},
			expectTotal: 6,
		},
		"offset does not change the total": {
			filter:      AnomalyFilter{Limit: 2, Offset: 4},
			expect:      []string{"c", "f"},
			expectTotal: 6,
		},
		"offset beyond the end": {
			filter:      AnomalyFilter{Limit: 2, Offset: 100},
			expect:      []string{},
			expectTotal: 6,
		},
		"limit within a restriction": {
			filter:      AnomalyFilter{DeviceIds: &[]string{"d1"}, Limit: 1},
			expect:      []string{"d"},
			expectTotal: 3,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			result, total, err := db.ListAnomalies(context.Background(), c.filter)
			if err != nil {
				t.Fatal(err)
			}
			if got := descriptions(result); !reflect.DeepEqual(got, c.expect) {
				t.Errorf("expected %v, got %v", c.expect, got)
			}
			if total != c.expectTotal {
				t.Errorf("expected total %v, got %v", c.expectTotal, total)
			}
		})
	}
}

// TestListAnomaliesPaginationCoversEveryRowOnce pins what the tie breakers in anomalySort are
// for: three anomalies share a timestamp, and a page boundary falls between them.
func TestListAnomaliesPaginationCoversEveryRowOnce(t *testing.T) {
	db := listTestStore(t)
	seen := []string{}
	for offset := int64(0); offset < 8; offset += 2 {
		page, total, err := db.ListAnomalies(context.Background(), AnomalyFilter{Limit: 2, Offset: offset})
		if err != nil {
			t.Fatal(err)
		}
		if total != 6 {
			t.Errorf("expected total 6 at offset %v, got %v", offset, total)
		}
		seen = append(seen, descriptions(page)...)
	}
	expect := []string{"e", "d", "a", "b", "c", "f"}
	if !reflect.DeepEqual(seen, expect) {
		t.Errorf("expected %v across all pages, got %v", expect, seen)
	}
}

func TestListAnomaliesIndex(t *testing.T) {
	db := listTestStore(t)
	cursor, err := db.anomalyCollection().Indexes().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer cursor.Close(context.Background())
	found := false
	for cursor.Next(context.Background()) {
		index := struct {
			Name string `bson:"name"`
			Key  bson.D `bson:"key"`
		}{}
		if err = cursor.Decode(&index); err != nil {
			t.Fatal(err)
		}
		if index.Name != "unix_timestamp_device_id" {
			continue
		}
		found = true
		expect := bson.D{{Key: "unix_timestamp", Value: int32(-1)}, {Key: "device", Value: int32(1)}, {Key: "_id", Value: int32(1)}}
		if !reflect.DeepEqual(index.Key, expect) {
			t.Errorf("expected keys %v, got %v", expect, index.Key)
		}
	}
	if err = cursor.Err(); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Error("index unix_timestamp_device_id was not created")
	}
}
