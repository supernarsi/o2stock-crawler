package middleware

import (
	"net/http"

	"o2stock-crawler/api"

	jsoniter "github.com/json-iterator/go"
)

var json = jsoniter.ConfigCompatibleWithStandardLibrary

type APIError struct {
	Status int
	Code   int
	Msg    string
}

func API(handler func(r *http.Request) (any, *APIError)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := handler(r)
		if err != nil {
			status := err.Status
			if status == 0 {
				status = http.StatusInternalServerError
			}
			code := err.Code
			if code == 0 {
				code = status
			}
			WriteJSONStatus(w, status, api.Error(code, err.Msg))
			return
		}
		WriteJSON(w, api.Success(data))
	}
}

func WriteJSON(w http.ResponseWriter, v any) {
	WriteJSONStatus(w, http.StatusOK, v)
}

// WriteJSONStatus 在提交状态码之前完成序列化并设置响应类型。
func WriteJSONStatus(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		data, _ = json.Marshal(api.Error(status, "internal server error"))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
