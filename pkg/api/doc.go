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
	"log/slog"
	"net/http"
	"strings"
	"sync"

	_ "github.com/SENERGY-Platform/anomaly-detection-service/docs"
	"github.com/gin-gonic/gin"
	"github.com/swaggo/swag"
)

// handleDoc godoc
// @Summary      OpenAPI document
// @Description  the generated swagger document of this service.
// @Tags         documentation
// @Produce      json
// @Success      200 {string} string
// @Failure      500 {string} string
// @Router       /doc [get]
func handleDoc(gc *gin.Context) {
	doc, err := readDoc()
	if err != nil {
		slog.ErrorContext(gc.Request.Context(), "unable to read the swagger doc", "error", err)
		gc.String(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}
	gc.Data(http.StatusOK, "application/json; charset=utf-8", doc)
}

// readDoc renders the swagger document once; it is compiled into the binary and does not change.
var readDoc = sync.OnceValues(func() ([]byte, error) {
	doc, err := swag.ReadDoc(docInstanceName)
	if err != nil {
		return nil, err
	}
	// the empty host is removed so developer-swagger-api can replace it; it is sensitive to
	// formatting, so a json round trip is not an option here
	return []byte(strings.Replace(doc, `"host": "",`, "", 1)), nil
})
