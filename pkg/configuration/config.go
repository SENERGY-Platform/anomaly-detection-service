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

package configuration

import (
	"fmt"
	"log/slog"
	"os"
	"time"
	// The image carries no zone database, so local_timezone resolves from the binary.
	_ "time/tzdata"

	envldr "github.com/SENERGY-Platform/go-env-loader"
	"github.com/SENERGY-Platform/go-service-base/config-hdl"
	"github.com/SENERGY-Platform/go-service-base/config-hdl/types"
	struct_logger "github.com/SENERGY-Platform/go-service-base/struct-logger"

	"reflect"
	"runtime/debug"
	"strings"
)

type Config struct {
	Debug                                bool         `json:"debug" env_var:"DEBUG"`
	KafkaUrl                             string       `json:"kafka_url" env_var:"KAFKA_URL"`
	KafkaConsumerGroup                   string       `json:"kafka_consumer_group" env_var:"KAFKA_CONSUMER_GROUP"`
	ValKeyUrl                            string       `json:"val_key_url" env_var:"VAL_KEY_URL"`
	DeviceRepositoryUrl                  string       `json:"device_repository_url" env_var:"DEVICE_REPOSITORY_URL"`
	DeviceSelectionUrl                   string       `json:"device_selection_url" env_var:"DEVICE_SELECTION_URL"`
	CacheInvalidationKafkaTopics         []string     `json:"cache_invalidation_kafka_topics" env_var:"CACHE_INVALIDATION_KAFKA_TOPICS"`
	CacheDuration                        string       `json:"cache_duration" env_var:"CACHE_DURATION"`
	NotificationUrl                      string       `json:"notification_url" env_var:"NOTIFICATION_URL"`
	NotificationTopic                    string       `json:"notification_topic" env_var:"NOTIFICATION_TOPIC"`
	NotificationsIgnoreDuplicatesWithinS int64        `json:"notifications_ignore_duplicates_within_seconds" env_var:"NOTIFICATIONS_IGNORE_DUPLICATES_WITHIN_SECONDS"`
	MongoUrl                             string       `json:"mongo_url" env_var:"MONGO_URL"`
	MongoUser                            string       `json:"mongo_user" env_var:"MONGO_USER"`
	MongoPassword                        types.Secret `json:"mongo_password" env_var:"MONGO_PASSWORD"`
	MongoAuthSource                      string       `json:"mongo_auth_source" env_var:"MONGO_AUTH_SOURCE"`
	MongoDatabase                        string       `json:"mongo_database" env_var:"MONGO_DATABASE"`
	MongoAnomalyCollection               string       `json:"mongo_anomaly_collection" env_var:"MONGO_ANOMALY_COLLECTION"`
	AnomalyDetectorAttribute             string       `json:"anomaly_detector_attribute" env_var:"ANOMALY_DETECTOR_ATTRIBUTE"`
	InitTopics                           bool         `json:"init_topics" env_var:"INIT_TOPICS"`
	ApiPort                              string       `json:"api_port" env_var:"API_PORT"`
	PermissionsV2Url                     string       `json:"permissions_v2_url" env_var:"PERMISSIONS_V2_URL"`
	ApiAccessLog                         bool         `json:"api_access_log" env_var:"API_ACCESS_LOG"`
	SilenceSweepInterval                 string       `json:"silence_sweep_interval" env_var:"SILENCE_SWEEP_INTERVAL"`
	MeterSwapWindow                      string       `json:"meter_swap_window" env_var:"METER_SWAP_WINDOW"`
	StuckHoursAttribute                  string       `json:"stuck_hours_attribute" env_var:"STUCK_HOURS_ATTRIBUTE"`
	MaxPerHourAttribute                  string       `json:"max_per_hour_attribute" env_var:"MAX_PER_HOUR_ATTRIBUTE"`
	QuietHoursAttribute                  string       `json:"quiet_hours_attribute" env_var:"QUIET_HOURS_ATTRIBUTE"`
	LocalTimezone                        string       `json:"local_timezone" env_var:"LOCAL_TIMEZONE"`

	LogLevel string       `json:"log_level"`
	logger   *slog.Logger `json:"-"`
}

func Load(location string) (conf Config, err error) {
	err = config_hdl.Load(&conf, nil, typeParser, nil, location)
	return conf, err
}

var typeParser = []config_hdl.EnvTypeParser{listTypeParser, types.SecretEnvTypeParser}

func listTypeParser() (reflect.Type, envldr.Parser) {
	return reflect.TypeOf([]string{}), listParser
}

func listParser(_ reflect.Type, val string, _ []string, kwParams map[string]string) (interface{}, error) {
	sep, ok := kwParams["sep"]
	if !ok {
		sep = ","
	}
	return strings.Split(val, sep), nil
}

// DefaultSilenceSweepInterval applies when SilenceSweepInterval is empty.
const DefaultSilenceSweepInterval = 5 * time.Minute

// GetSilenceSweepInterval parses SilenceSweepInterval. A value that is set but not a positive
// duration is an error, so a typo fails at startup instead of silently changing the interval.
func (this *Config) GetSilenceSweepInterval() (time.Duration, error) {
	return positiveDuration("silence_sweep_interval", this.SilenceSweepInterval, DefaultSilenceSweepInterval)
}

// DefaultMeterSwapWindow applies when MeterSwapWindow is empty.
const DefaultMeterSwapWindow = 2 * time.Hour

// GetMeterSwapWindow parses MeterSwapWindow, how far before a finding a recorded meter swap
// explains it. Like the sweep interval, a value that is set but invalid is an error.
func (this *Config) GetMeterSwapWindow() (time.Duration, error) {
	return positiveDuration("meter_swap_window", this.MeterSwapWindow, DefaultMeterSwapWindow)
}

// The defaults are the keys other consumers already read from the same devices.
const (
	DefaultStuckHoursAttribute = "maintenance/stuck-hours"
	DefaultMaxPerHourAttribute = "maintenance/max-per-hour"
	DefaultQuietHoursAttribute = "maintenance/quiet-hours"
	DefaultLocalTimezone       = "Europe/Berlin"
)

func (this *Config) GetStuckHoursAttribute() string {
	return valueOrDefault(this.StuckHoursAttribute, DefaultStuckHoursAttribute)
}

func (this *Config) GetMaxPerHourAttribute() string {
	return valueOrDefault(this.MaxPerHourAttribute, DefaultMaxPerHourAttribute)
}

func (this *Config) GetQuietHoursAttribute() string {
	return valueOrDefault(this.QuietHoursAttribute, DefaultQuietHoursAttribute)
}

// GetLocalLocation loads LocalTimezone, which quiet hours and the heating season are read in.
// A name that is set but unknown is an error, so a typo fails at startup.
func (this *Config) GetLocalLocation() (*time.Location, error) {
	name := valueOrDefault(this.LocalTimezone, DefaultLocalTimezone)
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("invalid local_timezone %q: %w", name, err)
	}
	return location, nil
}

func valueOrDefault(raw string, fallback string) string {
	if strings.TrimSpace(raw) == "" {
		return fallback
	}
	return strings.TrimSpace(raw)
}

func positiveDuration(name string, raw string, fallback time.Duration) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	duration, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", name, raw, err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("invalid %s %q: must be positive", name, raw)
	}
	return duration, nil
}

func (this *Config) GetLogger() *slog.Logger {
	if this.logger == nil {
		if this.Debug {
			this.LogLevel = "debug"
		}
		info, ok := debug.ReadBuildInfo()
		project := ""
		org := ""
		if ok {
			if parts := strings.Split(info.Main.Path, "/"); len(parts) > 2 {
				project = strings.Join(parts[2:], "/")
				org = strings.Join(parts[:2], "/")
			}
		}
		this.logger = struct_logger.New(
			struct_logger.Config{
				Handler:    struct_logger.JsonHandlerSelector,
				Level:      this.LogLevel,
				TimeFormat: time.RFC3339Nano,
				TimeUtc:    true,
				AddMeta:    true,
			},
			os.Stdout,
			org,
			project,
		)
		slog.SetDefault(this.logger)
		slog.SetLogLoggerLevel(slog.LevelInfo)
	}
	return this.logger
}
