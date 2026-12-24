package authn

import (
	"encore.app/internal/authcore"
	"net/http"
)

//encore:api public raw sensitive method=GET,POST,PUT path=/api/v1/role
func Roles(w http.ResponseWriter, r *http.Request) { serveRoles(w, r) }

func serveRoles(w http.ResponseWriter, r *http.Request) {
	runtime, err := authcore.Load()
	if err != nil {
		http.Error(w, "authentication unavailable", 503)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != runtime.Origin {
		http.Error(w, "forbidden", 403)
		return
	}
	runtime.Core.ManageRoles(w, r)
}

//encore:api public raw sensitive method=GET path=/api/v1/ui_elements/select/form
func MenuChoices(w http.ResponseWriter, r *http.Request) { serveMenu(w, r) }

func serveMenu(w http.ResponseWriter, r *http.Request) {
	runtime, err := authcore.Load()
	if err != nil {
		http.Error(w, "authentication unavailable", 503)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != runtime.Origin {
		http.Error(w, "forbidden", 403)
		return
	}
	runtime.Core.Menus(w, r)
}
