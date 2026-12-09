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

package controller

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

const (
	// silenceReceiptKey is a sorted set: member is the pair, score the last receipt in unix
	// milliseconds, which a float64 holds exactly.
	silenceReceiptKey = "silence_last_receipt"
	// silencePartitionKey is a hash: field is the pair, value the Kafka partition of its values.
	silencePartitionKey = "silence_partition"
	// silenceReportedKey is a hash: field is the device id, value the last receipt the reported
	// episode started from.
	silenceReportedKey = "silence_reported"
	// silenceResumedKey is a hash: field is the device id, value when its last reported episode
	// ended, unix milliseconds.
	silenceResumedKey = "silence_resumed"
)

// claimScript sets the reported marker unless it already names this episode, in one step, so two
// sweeps cannot both report it.
var claimScript = valkey.NewLuaScript(`
if redis.call('HGET', KEYS[1], ARGV[1]) == ARGV[2] then
	return 0
end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
return 1
`)

// unclaimScript removes the marker only if it still names this episode.
var unclaimScript = valkey.NewLuaScript(`
if redis.call('HGET', KEYS[1], ARGV[1]) == ARGV[2] then
	return redis.call('HDEL', KEYS[1], ARGV[1])
end
return 0
`)

type valkeySilenceStore struct {
	client valkey.Client
}

// silenceMember encodes a pair as a JSON array, which cannot be ambiguous whatever the ids contain.
func silenceMember(pair silencePair) string {
	b, _ := json.Marshal([2]string{pair.DeviceId, pair.ServiceId})
	return string(b)
}

func parseSilenceMember(member string) (silencePair, error) {
	parts := [2]string{}
	if err := json.Unmarshal([]byte(member), &parts); err != nil {
		return silencePair{}, err
	}
	return silencePair{DeviceId: parts[0], ServiceId: parts[1]}, nil
}

func silenceMillis(since time.Time) string {
	return strconv.FormatInt(since.UnixMilli(), 10)
}

func (this *valkeySilenceStore) Seen(ctx context.Context, pair silencePair, t time.Time) error {
	cmd := this.client.B().Zadd().Key(silenceReceiptKey).Gt().ScoreMember().ScoreMember(float64(t.UnixMilli()), silenceMember(pair)).Build()
	return this.client.Do(ctx, cmd).Error()
}

func (this *valkeySilenceStore) SetPartition(ctx context.Context, pair silencePair, partition int) error {
	cmd := this.client.B().Hset().Key(silencePartitionKey).FieldValue().FieldValue(silenceMember(pair), strconv.Itoa(partition)).Build()
	return this.client.Do(ctx, cmd).Error()
}

func (this *valkeySilenceStore) Init(ctx context.Context, pairs []silencePair, t time.Time) error {
	if len(pairs) == 0 {
		return nil
	}
	cmd := this.client.B().Zadd().Key(silenceReceiptKey).Nx().ScoreMember()
	for _, pair := range pairs {
		cmd = cmd.ScoreMember(float64(t.UnixMilli()), silenceMember(pair))
	}
	return this.client.Do(ctx, cmd.Build()).Error()
}

func (this *valkeySilenceStore) LastReceipts(ctx context.Context) (map[silencePair]silenceRecord, error) {
	scores, err := this.client.Do(ctx, this.client.B().Zrange().Key(silenceReceiptKey).Min("0").Max("-1").Withscores().Build()).AsZScores()
	if err != nil {
		return nil, err
	}
	partitions, err := this.client.Do(ctx, this.client.B().Hgetall().Key(silencePartitionKey).Build()).AsStrMap()
	if err != nil {
		return nil, err
	}
	result := make(map[silencePair]silenceRecord, len(scores))
	for _, score := range scores {
		// a member this service did not write is skipped here and removed by Forget
		pair, err := parseSilenceMember(score.Member)
		if err != nil {
			continue
		}
		record := silenceRecord{since: time.UnixMilli(int64(score.Score)).UTC()}
		if raw, ok := partitions[score.Member]; ok {
			if partition, err := strconv.Atoi(raw); err == nil {
				record.partition, record.hasPartition = partition, true
			}
		}
		result[pair] = record
	}
	return result, nil
}

func (this *valkeySilenceStore) Claim(ctx context.Context, deviceId string, since time.Time) (bool, error) {
	claimed, err := claimScript.Exec(ctx, this.client, []string{silenceReportedKey}, []string{deviceId, silenceMillis(since)}).AsInt64()
	return claimed == 1, err
}

func (this *valkeySilenceStore) Unclaim(ctx context.Context, deviceId string, since time.Time) error {
	return unclaimScript.Exec(ctx, this.client, []string{silenceReportedKey}, []string{deviceId, silenceMillis(since)}).Error()
}

func (this *valkeySilenceStore) Resume(ctx context.Context, deviceId string, t time.Time) error {
	cmd := this.client.B().Hset().Key(silenceResumedKey).FieldValue().FieldValue(deviceId, silenceMillis(t)).Build()
	return this.client.Do(ctx, cmd).Error()
}

func (this *valkeySilenceStore) Episodes(ctx context.Context) (map[string]silenceEpisode, error) {
	reported, err := this.client.Do(ctx, this.client.B().Hgetall().Key(silenceReportedKey).Build()).AsStrMap()
	if err != nil {
		return nil, err
	}
	resumed, err := this.client.Do(ctx, this.client.B().Hgetall().Key(silenceResumedKey).Build()).AsStrMap()
	if err != nil {
		return nil, err
	}
	result := map[string]silenceEpisode{}
	// a value this service did not write is skipped, as if the field were missing
	for deviceId, raw := range reported {
		if ms, err := strconv.ParseInt(raw, 10, 64); err == nil {
			episode := result[deviceId]
			episode.reported, episode.hasReported = time.UnixMilli(ms).UTC(), true
			result[deviceId] = episode
		}
	}
	for deviceId, raw := range resumed {
		if ms, err := strconv.ParseInt(raw, 10, 64); err == nil {
			episode := result[deviceId]
			episode.resumed, episode.hasResumed = time.UnixMilli(ms).UTC(), true
			result[deviceId] = episode
		}
	}
	return result, nil
}

func (this *valkeySilenceStore) Forget(ctx context.Context, keep map[silencePair]bool) error {
	keepDevices := map[string]bool{}
	for pair := range keep {
		keepDevices[pair.DeviceId] = true
	}
	keepMember := func(member string) bool {
		pair, err := parseSilenceMember(member)
		return err == nil && keep[pair]
	}
	keepDevice := func(deviceId string) bool {
		return keepDevices[deviceId]
	}
	remove := func(list []string, kept func(string) bool) (result []string) {
		for _, entry := range list {
			if !kept(entry) {
				result = append(result, entry)
			}
		}
		return result
	}

	members, err := this.client.Do(ctx, this.client.B().Zrange().Key(silenceReceiptKey).Min("0").Max("-1").Build()).AsStrSlice()
	if err != nil {
		return err
	}
	if list := remove(members, keepMember); len(list) > 0 {
		if err = this.client.Do(ctx, this.client.B().Zrem().Key(silenceReceiptKey).Member(list...).Build()).Error(); err != nil {
			return err
		}
	}
	for _, hash := range []struct {
		key  string
		kept func(string) bool
	}{{silencePartitionKey, keepMember}, {silenceReportedKey, keepDevice}, {silenceResumedKey, keepDevice}} {
		fields, err := this.client.Do(ctx, this.client.B().Hkeys().Key(hash.key).Build()).AsStrSlice()
		if err != nil {
			return err
		}
		if list := remove(fields, hash.kept); len(list) > 0 {
			if err = this.client.Do(ctx, this.client.B().Hdel().Key(hash.key).Field(list...).Build()).Error(); err != nil {
				return err
			}
		}
	}
	return nil
}
