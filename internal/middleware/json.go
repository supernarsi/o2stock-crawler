package middleware

import (
	"fmt"
	"io"
	"net/http"

	jsoniter "github.com/json-iterator/go"
)

const maxJSONBodyBytes = 2 << 20 // 2MB

// DecodeJSONBody 统一解析 JSON body（带大小上限保护，避免大请求体导致内存耗尽）
func DecodeJSONBody(r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()

	body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxJSONBodyBytes {
		return fmt.Errorf("request body too large (max %d bytes)", maxJSONBodyBytes)
	}
	if len(body) == 0 {
		return nil // 空 body 不报错
	}

	return jsoniter.Unmarshal(body, v)
}
