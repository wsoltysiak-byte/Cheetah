// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package api

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/router/middleware/session"
	service_log "github.com/wsoltysiak-byte/cheetah/v3/server/services/log"
)

const defaultStepLogPageSize = 5000

// GetStepLogs
//
//	@Summary	Get logs for a pipeline step
//	@Router		/repos/{repo_id}/logs/{pipeline_number}/{step_id} [get]
//	@Produce	json,plain
//	@Success	200	{array}		LogEntry				"JSON entries by default, or plain text when format=text"
//	@Failure	400	{string}	string					"Invalid log query"
//	@Header		200	{integer}	X-Log-Total-Lines		"Total number of entries for the step"
//	@Header		200	{integer}	X-Log-Returned-Lines	"Number of entries in this response"
//	@Header		200	{boolean}	X-Log-Truncated			"Whether this response omits any entries"
//	@Tags		Pipeline logs
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
//	@Param		step_id			path	int		true	"the step id"
//	@Param		tail			query	int		false	"Last N entries in line order; capped by the server and cannot be combined with offset or limit"	minimum(1)
//	@Param		offset			query	int		false	"Zero-based entry offset; without limit the server maximum is the page size"						minimum(0)
//	@Param		limit			query	int		false	"Maximum entries to return; capped by the server"													minimum(1)
//	@Param		format			query	string	false	"Output format"																						Enums(json,text)	default(json)
func GetStepLogs(c *gin.Context) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		c.String(http.StatusBadRequest, "invalid log query")
		return
	}
	if formats, ok := query["format"]; ok && (len(formats) != 1 || (formats[0] != "json" && formats[0] != "text")) {
		c.String(http.StatusBadRequest, "format must be json or text")
		return
	}
	page, err := parseStepLogPage(query)
	if err != nil {
		c.String(http.StatusBadRequest, "%s", err)
		return
	}

	step := session.Step(c)
	logStore := server.Config.Services.LogStore
	ctx := c.Request.Context()
	var entries []*model.LogEntry
	var total int64
	if pager, ok := logStore.(service_log.Pager); ok && page.Limit > 0 {
		entries, total, err = pager.LogFindPage(ctx, step, page)
	} else {
		entries, err = logStore.LogFind(ctx, step)
		total = int64(len(entries))
		if page.Limit > 0 {
			entries = sliceStepLogs(entries, page)
		}
	}
	if err != nil {
		handleDBError(c, err)
		return
	}

	returned := len(entries)
	c.Header("X-Log-Total-Lines", strconv.FormatInt(total, 10))
	c.Header("X-Log-Returned-Lines", strconv.Itoa(returned))
	c.Header("X-Log-Truncated", strconv.FormatBool(int64(returned) < total))
	if query.Get("format") == "text" {
		c.Header("Content-Type", "text/plain; charset=utf-8")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Status(http.StatusOK)
		if err := writeStepLogText(c.Writer, entries); err != nil {
			_ = c.Error(err)
		}
		return
	}
	// Preserve the backend's nil/empty distinction for unpaged JSON requests.
	if page.Limit > 0 && entries == nil {
		entries = []*model.LogEntry{}
	}
	c.JSON(http.StatusOK, entries)
}

func parseStepLogPage(query url.Values) (service_log.Page, error) {
	tail, err := stepLogQueryInt(query, "tail", 1)
	if err != nil {
		return service_log.Page{}, err
	}
	limit, err := stepLogQueryInt(query, "limit", 1)
	if err != nil {
		return service_log.Page{}, err
	}
	offset, err := stepLogQueryInt(query, "offset", 0)
	if err != nil {
		return service_log.Page{}, err
	}
	hasOffset := query.Has("offset")
	if tail > 0 && (hasOffset || limit > 0) {
		return service_log.Page{}, fmt.Errorf("tail cannot be combined with offset or limit")
	}

	maxLines := int(min(server.Config.WebUI.MaxPipelineLogLineCount, uint(math.MaxInt)))
	if maxLines == 0 {
		maxLines = defaultStepLogPageSize
	}
	switch {
	case tail > 0:
		return service_log.Page{Tail: true, Limit: min(tail, maxLines)}, nil
	case limit > 0:
		return service_log.Page{Offset: offset, Limit: min(limit, maxLines)}, nil
	case hasOffset:
		return service_log.Page{Offset: offset, Limit: maxLines}, nil
	default:
		return service_log.Page{}, nil
	}
}

func stepLogQueryInt(query url.Values, name string, minimum int) (int, error) {
	values, present := query[name]
	if !present {
		return 0, nil
	}
	n, err := strconv.Atoi(values[0])
	if len(values) != 1 || err != nil || n < minimum {
		return 0, fmt.Errorf("%s must be an integer greater than or equal to %d", name, minimum)
	}
	return n, nil
}

func sliceStepLogs(entries []*model.LogEntry, page service_log.Page) []*model.LogEntry {
	// File stores and existing addons expose only the complete log.
	byLine := func(a, b *model.LogEntry) int { return cmp.Compare(a.Line, b.Line) }
	if !slices.IsSortedFunc(entries, byLine) {
		entries = slices.Clone(entries)
		slices.SortStableFunc(entries, byLine)
	}
	start := min(page.Offset, len(entries))
	if page.Tail {
		start = max(0, len(entries)-page.Limit)
	}
	return entries[start : start+min(page.Limit, len(entries)-start)]
}

func writeStepLogText(w io.Writer, entries []*model.LogEntry) error {
	for i, entry := range entries {
		if i > 0 {
			if _, err := io.WriteString(w, "\n"); err != nil {
				return err
			}
		}
		// Data already contains the log bytes. Only JSON encoding uses base64.
		data := entry.Data
		if !utf8.Valid(data) {
			data = bytes.ToValidUTF8(data, []byte("\uFFFD"))
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}
