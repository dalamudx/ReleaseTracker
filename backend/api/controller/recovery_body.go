package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

type rollbackRequest struct {
	ID          *int64
	Include     bool
	Fingerprint string
	Scope       string
}

func rollbackBody(c *gin.Context) (out rollbackRequest, issues []gin.H) {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	decoder.UseNumber()
	var value any
	if e := decoder.Decode(&value); e != nil {
		var large *http.MaxBytesError
		if errors.As(e, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
		} else if e != io.EOF {
			c.JSON(422, gin.H{"detail": "Invalid rollback request"})
		}
		return
	}
	if decoder.Decode(new(any)) != io.EOF {
		c.JSON(422, gin.H{"detail": "Invalid rollback request"})
		return
	}
	if value == nil {
		return
	}
	body, ok := value.(map[string]any)
	if !ok {
		return out, []gin.H{{"type": "model_attributes_type", "loc": []string{"body"}, "msg": "Input should be a valid dictionary or object to extract fields from", "input": value}}
	}
	for _, key := range []string{"snapshot_id", "include_diff", "review_fingerprint", "recovery_scope"} {
		v, exists := body[key]
		if !exists || v == nil && key != "include_diff" {
			continue
		}
		issue := gin.H{"loc": []string{"body", key}, "input": v}
		switch key {
		case "snapshot_id":
			n, valid := int64(0), false
			kind, msg := "int_type", "Input should be a valid integer"
			switch v := v.(type) {
			case bool:
				valid = true
				if v {
					n = 1
				}
			case string:
				var e error
				n, e = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				valid = e == nil
				kind, msg = "int_parsing", "Input should be a valid integer, unable to parse string as an integer"
			case json.Number:
				n, valid = approvalInteger(v)
				kind, msg = "int_from_float", "Input should be a valid integer, got a number with a fractional part"
			}
			if valid {
				out.ID = &n
				continue
			}
			issue["type"], issue["msg"] = kind, msg
		case "include_diff":
			valid := false
			kind, msg := "bool_type", "Input should be a valid boolean"
			switch v := v.(type) {
			case bool:
				out.Include = v
				valid = true
			case string:
				kind, msg = "bool_parsing", "Input should be a valid boolean, unable to interpret input"
				switch strings.ToLower(v) {
				case "true", "t", "1", "yes", "y", "on":
					out.Include = true
					valid = true
				case "false", "f", "0", "no", "n", "off":
					valid = true
				}
			case json.Number:
				kind, msg = "bool_parsing", "Input should be a valid boolean, unable to interpret input"
				if n, ok := approvalInteger(v); ok && (n == 0 || n == 1) {
					valid = true
					out.Include = n == 1
				}
			}
			if valid {
				continue
			}
			issue["type"], issue["msg"] = kind, msg
		case "recovery_scope":
			if v == "container_images" || v == "workload_spec" {
				out.Scope = v.(string)
				continue
			}
			issue["type"], issue["msg"] = "value_error", "Invalid recovery scope"
		case "review_fingerprint":
			var ok bool
			out.Fingerprint, ok = v.(string)
			if ok {
				continue
			}
			issue["type"], issue["msg"] = "string_type", "Input should be a valid string"
		}
		issues = append(issues, issue)
	}
	return
}
