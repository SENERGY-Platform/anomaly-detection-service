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

// Package api is the service's read-only HTTP surface over the stored anomalies.
package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/controller/anomalystore"
	gin_mw "github.com/SENERGY-Platform/gin-middleware"
	"github.com/SENERGY-Platform/go-service-base/struct-logger/attributes"
	permissions "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/gin-gonic/gin"
)

// Store is the read side of the anomaly store.
type Store interface {
	ListAnomalies(ctx context.Context, filter anomalystore.AnomalyFilter) (result []anomalystore.Anomaly, total int64, err error)
}

// Permissions is the part of the permissions-v2 client this service uses.
// *permissions.ClientImpl satisfies it.
type Permissions interface {
	CheckMultiplePermissionsContext(ctx context.Context, token string, topicId string, ids []string, permission ...permissions.Permission) (access map[string]bool, err error, code int)
	ListAccessibleResourceIdsContext(ctx context.Context, token string, topicId string, options permissions.ListOptions, permission ...permissions.Permission) (ids []string, err error, code int)
}

var (
	_ Store       = &anomalystore.Mongo{}
	_ Permissions = &permissions.ClientImpl{}
)

// New builds the gin engine.
//
// The swag general API annotations live here because this is the file the generate directive in
// doc_gen.go points swag at.
//
// @title        anomaly-detection-service API
// @version      1.0
// @description  Read access to the anomalies this service has found and stored. Every read is restricted to the devices the calling user may read, checked against permissions-v2.
// @license.name Apache 2.0
// @license.url  http://www.apache.org/licenses/LICENSE-2.0.html
// @BasePath     /
// @securityDefinitions.apikey Bearer
// @in header
// @name Authorization
func New(config configuration.Config, store Store, perm Permissions) (*gin.Engine, error) {
	if store == nil {
		return nil, errors.New("api needs a store")
	}
	// Without a permissions client every read would be unrestricted, so this is fatal rather
	// than a degraded mode.
	if perm == nil {
		return nil, errors.New("api needs a permissions client")
	}
	logger := config.GetLogger()
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.Use(gin_mw.StructRecoveryHandler(logger, gin_mw.DefaultRecoveryFunc))
	if config.ApiAccessLog {
		// /health is polled every few seconds and would be the only thing anyone ever read.
		engine.Use(gin_mw.StructLoggerHandler(
			logger.With(attributes.LogRecordTypeKey, attributes.HttpAccessLogRecordTypeVal),
			attributes.Provider,
			[]string{"/health"},
			nil,
		))
	}
	engine.Use(gin_mw.ErrorHandler(func(error) int { return http.StatusInternalServerError }, ", "))

	engine.GET("/health", handleHealth)
	engine.GET("/doc", handleDoc)
	engine.GET("/anomalies", handleListAnomalies(logger, store, perm))
	return engine, nil
}

// Start serves the API until ctx is done.
func Start(ctx context.Context, wg *sync.WaitGroup, config configuration.Config, store Store, perm Permissions) error {
	if strings.TrimSpace(config.PermissionsV2Url) == "" {
		return errors.New("PERMISSIONS_V2_URL must not be empty")
	}
	if strings.TrimSpace(config.ApiPort) == "" {
		return errors.New("API_PORT must not be empty")
	}
	engine, err := New(config, store, perm)
	if err != nil {
		return err
	}
	logger := config.GetLogger()
	server := &http.Server{
		Addr:              ":" + config.ApiPort,
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Info("listening on api server", "addr", server.Addr)
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("api server error", attributes.ErrorKey, err)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			logger.Warn("api server did not shut down cleanly", attributes.ErrorKey, err)
		}
	}()
	return nil
}

// handleHealth godoc
// @Summary      liveness probe
// @Description  answers as soon as the process is up; checks nothing downstream.
// @Tags         health
// @Produce      plain
// @Success      200
// @Router       /health [get]
func handleHealth(gc *gin.Context) {
	gc.Status(http.StatusOK)
}
