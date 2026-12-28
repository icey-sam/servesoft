package network

import (
	"encoding/json"
	"log"
	"net/http"
)

type Responses struct{}

type jsonRes struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

// main response function
func res(w http.ResponseWriter, _ *http.Request, statusCode int, message string, data any) {
	if statusCode == http.StatusNoContent {
		w.WriteHeader(statusCode)
		return
	}

	resp := jsonRes{
		Success: statusCode >= 200 && statusCode < 400,
		Message: message,
		Data:    data,
	}

	payload, err := json.Marshal(resp)
	if err != nil {
		log.Printf("network: failed to marshal json response: %v", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"success":false,"message":"internal server error","data":null}`))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_, _ = w.Write(payload)
}

/**
successful
*/

// get request
func (Responses) RespondOk(w http.ResponseWriter, r *http.Request, data any, message ...string) {
	msg := "successful"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusOK, msg, data)
}

// post request
func (Responses) RespondCreated(w http.ResponseWriter, r *http.Request, data any, message ...string) {
	msg := "created successfully"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusCreated, msg, data)
}

// accepted request
func (Responses) RespondAccepted(w http.ResponseWriter, r *http.Request) {
	res(w, r, http.StatusAccepted, "process initiated", nil)
}

// put request
func (Responses) RespondUpdated(w http.ResponseWriter, r *http.Request) {
	res(w, r, http.StatusNoContent, "updated", nil)
}

// delete request
func (Responses) RespondDeleted(w http.ResponseWriter, r *http.Request) {
	res(w, r, http.StatusNoContent, "deleted", nil)
}

/**
end successful
*/

/**
failed (4xx)
*/

// bad request
func (Responses) RespondBadRequest(w http.ResponseWriter, r *http.Request, message ...string) {
	msg := "bad request"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusBadRequest, msg, nil)
}

// unauthorized request
func (Responses) RespondUnauthorized(w http.ResponseWriter, r *http.Request) {
	res(w, r, http.StatusUnauthorized, "unauthorized", nil)
}

// too many requests
func (Responses) RespondTooManyRequests(w http.ResponseWriter, r *http.Request, message ...string) {
	msg := "too many requests"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusTooManyRequests, msg, nil)
}

// forbidden
func (Responses) RespondForbidden(w http.ResponseWriter, r *http.Request, data ...any) {
	var payload any
	if len(data) > 0 {
		payload = data[0]
	}
	res(w, r, http.StatusForbidden, "forbidden", payload)
}

// method not allowed
func (Responses) RespondMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	res(w, r, http.StatusMethodNotAllowed, "method not allowed", nil)
}

/**
end failed (4xx)
*/

/**
server errors (5xx)
*/

// internal server error
func (Responses) RespondInternalServerError(w http.ResponseWriter, r *http.Request, message ...string) {
	msg := "internal server error"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusInternalServerError, msg, nil)
}

// bad gateway
func (Responses) RespondBadGateway(w http.ResponseWriter, r *http.Request, message ...string) {
	msg := "bad gateway"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusBadGateway, msg, nil)
}

// service unavailable
func (Responses) RespondServiceUnavailable(w http.ResponseWriter, r *http.Request, message ...string) {
	msg := "service unavailable"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusServiceUnavailable, msg, nil)
}

// gateway timeout
func (Responses) RespondGatewayTimeout(w http.ResponseWriter, r *http.Request, message ...string) {
	msg := "gateway timeout"
	if len(message) > 0 {
		msg = message[0]
	}
	res(w, r, http.StatusGatewayTimeout, msg, nil)
}

/**
end server errors (5xx)
*/

/*
*
dynamic not implemented
*/

// dynamic response
func (Responses) RespondDynamic(w http.ResponseWriter, r *http.Request, statusCode int, message string, data any) {
	res(w, r, statusCode, message, data)
}

/**
end dynamic not implemented
*/
