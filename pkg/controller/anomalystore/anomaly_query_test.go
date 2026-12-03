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
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

func TestBsonFieldNames(t *testing.T) {
	if AnomalyBson.Device != "device" {
		t.Errorf("expected %q, got %q", "device", AnomalyBson.Device)
	}
	if AnomalyBson.Handler != "handler" {
		t.Errorf("expected %q, got %q", "handler", AnomalyBson.Handler)
	}
	if anomalyUnixTimestampField != "unix_timestamp" {
		t.Errorf("expected %q, got %q", "unix_timestamp", anomalyUnixTimestampField)
	}
}

func TestBsonFieldNamePanicsOnUnknownField(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected a panic for an unknown field name")
		}
	}()
	_ = bsonFieldName[Anomaly]("NoSuchField")
}

func TestAnomalyQuery(t *testing.T) {
	from, to := int64(100), int64(200)
	none := []string{}
	var nilSlice []string
	one := []string{"device-1"}
	cases := map[string]struct {
		filter AnomalyFilter
		expect bson.M
	}{
		"empty filter": {
			filter: AnomalyFilter{},
			expect: bson.M{},
		},
		// The dangerous case: a caller that may read nothing must select nothing. If the
		// restriction were dropped here, it would get every customer's anomalies.
		"device restriction set but empty": {
			filter: AnomalyFilter{DeviceIds: &none},
			expect: bson.M{"device": bson.M{"$in": []string{}}},
		},
		// A nil slice behind the pointer is the same restriction; it must not reach bson as
		// null, because $in: null matches documents instead of nothing.
		"device restriction pointing at a nil slice": {
			filter: AnomalyFilter{DeviceIds: &nilSlice},
			expect: bson.M{"device": bson.M{"$in": []string{}}},
		},
		"device restriction with one device": {
			filter: AnomalyFilter{DeviceIds: &one},
			expect: bson.M{"device": bson.M{"$in": []string{"device-1"}}},
		},
		"handlers only": {
			filter: AnomalyFilter{Handlers: []string{"big_jump"}},
			expect: bson.M{"handler": bson.M{"$in": []string{"big_jump"}}},
		},
		"empty handler list is no restriction": {
			filter: AnomalyFilter{Handlers: []string{}},
			expect: bson.M{},
		},
		"from is inclusive": {
			filter: AnomalyFilter{From: &from},
			expect: bson.M{"unix_timestamp": bson.M{"$gte": int64(100)}},
		},
		"to is exclusive": {
			filter: AnomalyFilter{To: &to},
			expect: bson.M{"unix_timestamp": bson.M{"$lt": int64(200)}},
		},
		"everything at once": {
			filter: AnomalyFilter{DeviceIds: &one, Handlers: []string{"big_jump"}, From: &from, To: &to, Limit: 10, Offset: 5},
			expect: bson.M{
				"device":         bson.M{"$in": []string{"device-1"}},
				"handler":        bson.M{"$in": []string{"big_jump"}},
				"unix_timestamp": bson.M{"$gte": int64(100), "$lt": int64(200)},
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			query := anomalyQuery(c.filter)
			if !reflect.DeepEqual(query, c.expect) {
				t.Errorf("expected %#v, got %#v", c.expect, query)
			}
		})
	}
}

// TestAnomalyQueryEncodesEmptyRestrictionAsEmptyArray pins the encoding, not just the Go value:
// the driver writes a nil slice as null, and $in: null is a different query than $in: [].
func TestAnomalyQueryEncodesEmptyRestrictionAsEmptyArray(t *testing.T) {
	var nilSlice []string
	raw, err := bson.Marshal(anomalyQuery(AnomalyFilter{DeviceIds: &nilSlice}))
	if err != nil {
		t.Fatal(err)
	}
	decoded := bson.Raw(raw)
	in, err := decoded.LookupErr("device", "$in")
	if err != nil {
		t.Fatal(err)
	}
	if in.Type != bson.TypeArray {
		t.Fatalf("device.$in is %v, not an array", in.Type)
	}
	values, err := in.Array().Values()
	if err != nil {
		t.Fatalf("unable to read device.$in: %v", err)
	}
	if len(values) != 0 {
		t.Errorf("expected an empty array, got %v", values)
	}
}

func TestAnomalySortBreaksTiesTotally(t *testing.T) {
	expect := bson.D{
		{Key: "unix_timestamp", Value: -1},
		{Key: "device", Value: 1},
		{Key: "_id", Value: 1},
	}
	if !reflect.DeepEqual(anomalySort, expect) {
		t.Errorf("expected %#v, got %#v", expect, anomalySort)
	}
}
