package authn

import (
	"encore.app/internal/authcore"
	"net/http"
)

//encore:api public raw sensitive method=POST path=/api/v1/user
func WriteMember(w http.ResponseWriter, r *http.Request) { serveMembers(w, r) }

//encore:api public raw sensitive method=PUT path=/api/v1/user/update
func UpdateSelf(w http.ResponseWriter, r *http.Request) { serveMembers(w, r) }

func serveMembers(w http.ResponseWriter, r *http.Request) {
	runtime, err := authcore.Load()
	if err != nil {
		http.Error(w, "authentication unavailable", 503)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != runtime.Origin {
		http.Error(w, "forbidden", 403)
		return
	}
	runtime.Core.Members(w, r)
}
