package server

import "github.com/HosHaggag/rubban/internal/apierr"

// A RouteHandler claims a request by returning handled=true. Handlers are registered from init()
// functions in the file, or package, that owns the feature, so independent features never need to
// edit a shared switch. status 0 means 200.
type RouteHandler func(b *Backend, q *Request) (result any, status int, handled bool, err error)

var routeHandlers []RouteHandler

// RegisterRoutes adds a handler to the chain dispatch tries after the core routes. Call it from an
// init() function; registration is not safe once the server is serving.
func RegisterRoutes(h RouteHandler) { routeHandlers = append(routeHandlers, h) }

// dispatchMore tries every registered handler; unclaimed routes are 404.
func (b *Backend) dispatchMore(q *Request) (any, int, error) {
	for _, h := range routeHandlers {
		if result, status, handled, err := h(b, q); handled {
			if err != nil {
				return nil, 0, err
			}
			if status == 0 {
				status = 200
			}
			return result, status, nil
		}
	}
	return nil, 0, apierr.New("API route not found", 404)
}
