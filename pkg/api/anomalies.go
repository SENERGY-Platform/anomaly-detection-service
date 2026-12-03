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

package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/controller/anomalystore"
	"github.com/SENERGY-Platform/go-service-base/struct-logger/attributes"
	permissions "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/gin-gonic/gin"
)

const (
	// devicesTopic is the permissions-v2 topic an anomaly's device belongs to.
	devicesTopic = "devices"

	defaultLimit = 100
	maxLimit     = 1000

	// maxRequestedDeviceIds bounds how long the permission check runs and how large the
	// request to permissions-v2 may grow.
	maxRequestedDeviceIds = 1000

	// maxRequestedHandlers is generous: the service registers a handful of detectors, and the
	// bound exists to cap the parsing work, not to limit a realistic caller.
	maxRequestedHandlers = 100

	// permissionCheckBatchSize keeps the ids below the URL length permissions-v2 accepts;
	// it sends them as one comma separated query parameter. Other services batch at 100 too.
	permissionCheckBatchSize = 100
)

// AnomaliesResponse is the body of GET /anomalies.
type AnomaliesResponse struct {
	// Total is how many anomalies match the request before limit and offset are applied.
	Total int64 `json:"total"`
	// Anomalies is never null, an empty result is an empty list.
	Anomalies []anomalystore.Anomaly `json:"anomalies"`
}

// handleListAnomalies godoc
// @Summary      list stored anomalies
// @Description  Lists the anomalies this service has found, newest first. The result is always restricted to the devices the token may read: device_ids narrows that set further, it cannot widen it. Devices the token may not read are left out silently, and the response says nothing about them.
// @Tags         anomalies
// @Security     Bearer
// @Param        device_ids query string false "device ids, comma separated; defaults to every device the token may read"
// @Param        handlers   query string false "detector names, comma separated"
// @Param        from       query integer false "unix seconds, inclusive"
// @Param        to         query integer false "unix seconds, exclusive"
// @Param        limit      query integer false "1 to 1000, default 100"
// @Param        offset     query integer false "default 0"
// @Produce      json
// @Success      200 {object} AnomaliesResponse
// @Failure      400 {string} string
// @Failure      401 {string} string
// @Failure      403 {string} string
// @Failure      500 {string} string
// @Router       /anomalies [get]
func handleListAnomalies(logger *slog.Logger, store Store, perm Permissions) gin.HandlerFunc {
	return func(gc *gin.Context) {
		// The token is checked before the query is read, so an anonymous caller cannot make
		// this handler work through a long parameter.
		token := strings.TrimSpace(gc.GetHeader("Authorization"))
		if token == "" {
			gc.String(http.StatusUnauthorized, "missing Authorization header")
			return
		}

		filter, requested, err := parseAnomalyQuery(gc)
		if err != nil {
			gc.String(http.StatusBadRequest, err.Error())
			return
		}

		allowed, err, code := accessibleDevices(gc.Request.Context(), perm, token, requested)
		if err != nil {
			// The error may name internal hosts, so it goes to the log and not to the caller.
			logger.ErrorContext(gc.Request.Context(), "permission check failed", attributes.ErrorKey, err, "code", code)
			gc.String(code, http.StatusText(code))
			return
		}
		// The restriction is set in every path, even when it is empty. A caller that may read
		// no device must get nothing; an unset restriction would hand it every stored anomaly.
		filter.DeviceIds = &allowed

		result, total, err := store.ListAnomalies(gc.Request.Context(), filter)
		if err != nil {
			logger.ErrorContext(gc.Request.Context(), "unable to list anomalies", attributes.ErrorKey, err)
			gc.String(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
			return
		}
		if result == nil {
			result = []anomalystore.Anomaly{}
		}
		gc.JSON(http.StatusOK, AnomaliesResponse{Total: total, Anomalies: result})
	}
}

// accessibleDevices reduces the requested devices to those the token may read, or, when nothing
// was requested, lists every device it may read.
//
// It returns a non-nil slice on success, empty when the token may read nothing.
func accessibleDevices(ctx context.Context, perm Permissions, token string, requested *[]string) (allowed []string, err error, code int) {
	allowed = []string{}
	if requested == nil {
		// ListOptions{} is unlimited in permissions-v2 v1.2.1: the server applies no default
		// page size and sets $limit only for a Limit above 0, so there is nothing to page.
		ids, err, code := perm.ListAccessibleResourceIdsContext(ctx, token, devicesTopic, permissions.ListOptions{}, permissions.Read)
		if err != nil {
			return nil, err, upstreamStatus(code)
		}
		for _, id := range ids {
			if id != "" {
				allowed = append(allowed, id)
			}
		}
		return allowed, nil, http.StatusOK
	}
	for batch := range slices.Chunk(*requested, permissionCheckBatchSize) {
		// An error in any batch fails the whole request: a partial answer would look like a
		// complete one.
		access, err, code := perm.CheckMultiplePermissionsContext(ctx, token, devicesTopic, batch, permissions.Read)
		if err != nil {
			return nil, err, upstreamStatus(code)
		}
		for _, id := range batch {
			// An id missing from the answer counts as denied.
			if access[id] {
				allowed = append(allowed, id)
			}
		}
	}
	return allowed, nil, http.StatusOK
}

// upstreamStatus keeps a client error from permissions-v2 visible and turns everything else into
// 500. A code outside that range, which the client also returns as 0 on a failure to build the
// request, must never become a success.
func upstreamStatus(code int) int {
	if code >= 400 && code < 500 {
		return code
	}
	return http.StatusInternalServerError
}

// parseAnomalyQuery reads the query parameters. None of them is required.
//
// requested is nil when the caller named no device, which means every device it may read. It is
// non-nil and possibly empty when it named devices, which is a restriction either way.
func parseAnomalyQuery(gc *gin.Context) (filter anomalystore.AnomalyFilter, requested *[]string, err error) {
	ids, ok, err := parseIdList(gc, "device_ids", maxRequestedDeviceIds)
	if err != nil {
		return filter, nil, err
	}
	if ok {
		requested = &ids
	}
	handlers, ok, err := parseIdList(gc, "handlers", maxRequestedHandlers)
	if err != nil {
		return filter, nil, err
	}
	if ok {
		filter.Handlers = handlers
	}
	if filter.From, err = parseOptionalInt(gc, "from"); err != nil {
		return filter, nil, err
	}
	if filter.To, err = parseOptionalInt(gc, "to"); err != nil {
		return filter, nil, err
	}

	filter.Limit = defaultLimit
	if raw := strings.TrimSpace(gc.Query("limit")); raw != "" {
		limit, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || limit < 1 || limit > maxLimit {
			return filter, nil, fmt.Errorf("limit must be a whole number between 1 and %v", maxLimit)
		}
		filter.Limit = limit
	}
	if raw := strings.TrimSpace(gc.Query("offset")); raw != "" {
		offset, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || offset < 0 {
			return filter, nil, fmt.Errorf("offset must be a whole number of at least 0")
		}
		filter.Offset = offset
	}
	return filter, requested, nil
}

// parseIdList reads a comma separated parameter, given once or repeated. ok is false when the
// parameter was not given at all or was given empty, which is not the same as an empty list.
//
// The number of parts is counted before anything is built, because that count is the only bound
// on the work here and a request URI holds about a million characters.
func parseIdList(gc *gin.Context, name string, max int) (result []string, ok bool, err error) {
	raw := strings.Join(gc.QueryArray(name), ",")
	if strings.TrimSpace(raw) == "" {
		return nil, false, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > max {
		return nil, false, fmt.Errorf("%v must not name more than %v entries", name, max)
	}
	result = []string{}
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, duplicate := seen[part]; duplicate {
			continue
		}
		seen[part] = struct{}{}
		result = append(result, part)
	}
	return result, true, nil
}

func parseOptionalInt(gc *gin.Context, name string) (*int64, error) {
	raw := strings.TrimSpace(gc.Query(name))
	if raw == "" {
		return nil, nil
	}
	// ParseInt rejects a value that does not fit into int64 rather than wrapping it.
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%v must be a whole number of unix seconds", name)
	}
	return &value, nil
}
