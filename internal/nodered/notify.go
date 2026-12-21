package nodered

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"project/internal/service"
	"project/pkg/utils"
)

func Notify(c *gin.Context) {
	fail := func(code int) { c.JSON(code, gin.H{"code": code, "message": http.StatusText(code)}) }
	raw, _ := c.Get("claims")
	user, _ := raw.(*utils.UserClaims)
	key := c.GetHeader("x-api-key")
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	if user == nil || user.ID == "" || user.Delegated || user.Authority != "TENANT_ADMIN" || user.TenantID == "" || user.TenantID != os.Getenv("TP_NODE_RED_TENANT_ID") || key == "" || c.GetHeader("x-token") != "" || subtle.ConstantTimeCompare([]byte(digest), []byte(os.Getenv("TP_NODE_RED_NOTIFY_KEY_SHA256"))) != 1 {
		fail(403)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
	var n service.NodeRedNotification
	if c.ShouldBindJSON(&n) != nil || !n.Valid() {
		fail(400)
		return
	}
	allowed := false
	for _, id := range strings.Split(os.Getenv("TP_NODE_RED_NOTIFY_GROUPS"), ",") {
		if n.GroupID == strings.TrimSpace(id) {
			allowed = true
			break
		}
	}
	if !allowed {
		fail(403)
		return
	}
	err := service.QueueNodeRedNotification(c.Request.Context(), user.TenantID, n)
	if errors.Is(err, service.ErrNodeRedConflict) {
		fail(409)
		return
	}
	if err != nil {
		fail(503)
		return
	}
	c.JSON(200, gin.H{"code": 200, "message": "success", "data": gin.H{"status": "accepted", "eventId": n.EventID}})
}
