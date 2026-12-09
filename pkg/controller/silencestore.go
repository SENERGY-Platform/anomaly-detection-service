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
	// silenceReportedKey is a hash: field is the pair, value the last receipt of the reported episode.
	silenceReportedKey = "silence_reported"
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

func silenceEpisode(since time.Time) string {
	return strconv.FormatInt(since.UnixMilli(), 10)
}

func (this *valkeySilenceStore) Seen(ctx context.Context, pair silencePair, t time.Time) error {
	cmd := this.client.B().Zadd().Key(silenceReceiptKey).Gt().ScoreMember().ScoreMember(float64(t.UnixMilli()), silenceMember(pair)).Build()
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

func (this *valkeySilenceStore) LastReceipts(ctx context.Context) (map[silencePair]time.Time, error) {
	scores, err := this.client.Do(ctx, this.client.B().Zrange().Key(silenceReceiptKey).Min("0").Max("-1").Withscores().Build()).AsZScores()
	if err != nil {
		return nil, err
	}
	result := make(map[silencePair]time.Time, len(scores))
	for _, score := range scores {
		// a member this service did not write is skipped here and removed by Forget
		pair, err := parseSilenceMember(score.Member)
		if err != nil {
			continue
		}
		result[pair] = time.UnixMilli(int64(score.Score)).UTC()
	}
	return result, nil
}

func (this *valkeySilenceStore) Claim(ctx context.Context, pair silencePair, since time.Time) (bool, error) {
	claimed, err := claimScript.Exec(ctx, this.client, []string{silenceReportedKey}, []string{silenceMember(pair), silenceEpisode(since)}).AsInt64()
	return claimed == 1, err
}

func (this *valkeySilenceStore) Unclaim(ctx context.Context, pair silencePair, since time.Time) error {
	return unclaimScript.Exec(ctx, this.client, []string{silenceReportedKey}, []string{silenceMember(pair), silenceEpisode(since)}).Error()
}

func (this *valkeySilenceStore) Forget(ctx context.Context, keep map[silencePair]bool) error {
	members, err := this.client.Do(ctx, this.client.B().Zrange().Key(silenceReceiptKey).Min("0").Max("-1").Build()).AsStrSlice()
	if err != nil {
		return err
	}
	fields, err := this.client.Do(ctx, this.client.B().Hkeys().Key(silenceReportedKey).Build()).AsStrSlice()
	if err != nil {
		return err
	}
	forget := func(list []string) (result []string) {
		for _, member := range list {
			pair, err := parseSilenceMember(member)
			if err != nil || !keep[pair] {
				result = append(result, member)
			}
		}
		return result
	}
	if remove := forget(members); len(remove) > 0 {
		if err = this.client.Do(ctx, this.client.B().Zrem().Key(silenceReceiptKey).Member(remove...).Build()).Error(); err != nil {
			return err
		}
	}
	if remove := forget(fields); len(remove) > 0 {
		if err = this.client.Do(ctx, this.client.B().Hdel().Key(silenceReportedKey).Field(remove...).Build()).Error(); err != nil {
			return err
		}
	}
	return nil
}
