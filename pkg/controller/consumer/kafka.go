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

package consumer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	"github.com/segmentio/kafka-go"
)

func StartKafkaLastOffsetConsumerGroup(ctx context.Context, wg *sync.WaitGroup, broker string, groupId string, topics []string, listener func(msg model.ConsumerMessage) error, errhandler func(topic string, err error)) error {
	if len(topics) == 0 {
		return nil
	}
	if len(topics) > 20 {
		slog.Info("consume", "topic-count", len(topics))
	} else {
		slog.Info("consume", "topics", fmt.Sprintf("%#v", topics))
	}

	kafkaErrorLogger := slog.NewLogLogger(slog.Default().Handler(), slog.LevelError)
	kafkaErrorLogger.SetPrefix("[KAFKA-ERROR] ")

	r := kafka.NewReader(kafka.ReaderConfig{
		StartOffset:            kafka.LastOffset,
		GroupBalancers:         []kafka.GroupBalancer{kafka.RoundRobinGroupBalancer{}, kafka.RangeGroupBalancer{}},
		CommitInterval:         0, //synchronous commits
		Brokers:                []string{broker},
		GroupID:                groupId,
		GroupTopics:            topics,
		Logger:                 log.New(io.Discard, "", 0),
		ErrorLogger:            kafkaErrorLogger,
		WatchPartitionChanges:  true,
		PartitionWatchInterval: time.Minute,
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer r.Close()
		defer func() {
			if len(topics) > 20 {
				slog.Info("close consumer", "topic-count", len(topics))
			} else {
				slog.Info("close consumer", "topics", fmt.Sprintf("%#v", topics))
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			default:
				m, err := r.FetchMessage(ctx)
				if err == io.EOF || errors.Is(err, context.Canceled) {
					return
				}
				topic := m.Topic
				if err != nil {
					slog.Error("ERROR: while consuming topic", "topic", topic, "error", err)
					errhandler(topic, err)
					return
				}

				err = retry(func() error {
					return listener(model.ConsumerMessage{
						Topic:         topic,
						Partition:     m.Partition,
						Offset:        m.Offset,
						HighWaterMark: m.HighWaterMark,
						Message:       m.Value,
						Timestamp:     m.Time,
					})
				}, func(n int64) time.Duration {
					return time.Duration(n) * time.Second
				}, 10*time.Minute)

				if err != nil {
					slog.Error("ERROR: unable to handle message (no commit)", "topic", topic, "error", err)
					errhandler(topic, err)
				} else {
					err = r.CommitMessages(ctx, m)
				}
			}
		}
	}()
	return nil
}

func retry(f func() error, waitProvider func(n int64) time.Duration, timeout time.Duration) (err error) {
	err = errors.New("initial")
	start := time.Now()
	for i := int64(1); err != nil && time.Since(start) < timeout; i++ {
		err = f()
		if err != nil {
			slog.Error("ERROR: kafka listener error", "error", err)
			wait := waitProvider(i)
			if time.Since(start)+wait < timeout {
				slog.Error("ERROR: retry", "wait", wait.String())
				time.Sleep(wait)
			} else {
				return err
			}
		}
	}
	return err
}

func getBroker(bootstrapUrl string) (result []string, err error) {
	conn, err := kafka.Dial("tcp", bootstrapUrl)
	if err != nil {
		return result, err
	}
	defer conn.Close()
	brokers, err := conn.Brokers()
	if err != nil {
		return result, err
	}
	for _, broker := range brokers {
		result = append(result, net.JoinHostPort(broker.Host, strconv.Itoa(broker.Port)))
	}
	return result, nil
}
