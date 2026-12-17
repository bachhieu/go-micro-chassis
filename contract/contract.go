// Package contract is the convention between a service and its callers: one
// response, one kind of error and two kinds of paging. It knows no transport:
// transport/http, transport/fiber and transport/grpc translate it.
//
//	var ErrOrderNotFound = contract.NotFound(404001, "order not found")
//
// Business code returns such an error, and the transport answers with the
// right status:
//
//	{"code": 404001, "message": "order not found"}
package contract

// Code and message of a Response that is not an error.
const (
	CodeOK    = 0
	MessageOK = "success"
)

// StatusClientGone is the HTTP status of a request canceled because its client
// closed the connection. Nobody receives it: it keeps these requests apart from
// the failures of the server in the logs and the metrics.
const StatusClientGone = 499

// Response is the body of every answer.
type Response struct {
	// Code is CodeOK, or the code of the Error.
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
	// Paging is a Page or a Cursor when Data is a part of a list.
	Paging any `json:"paging,omitempty"`
}

// OK returns the response that carries data.
func OK(data any) Response {
	return Response{Code: CodeOK, Message: MessageOK, Data: data}
}

// OKPage returns the response that carries one page of a list.
func OKPage(data any, page Page) Response {
	r := OK(data)
	r.Paging = page
	return r
}

// OKCursor returns the response that carries a part of a list. next is the
// cursor of the part after it, "" when there is none.
func OKCursor(data any, next string) Response {
	r := OK(data)
	r.Paging = Cursor{NextCursor: next}
	return r
}

// Fail returns the response of e. It holds nothing of the cause of e.
func Fail(e *Error) Response {
	return Response{Code: e.Code, Message: e.Message}
}
