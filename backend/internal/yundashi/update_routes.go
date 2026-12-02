package yundashi

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
)

func (b *Bridge) ensureUpdateManager() *UpdateManager {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.updater == nil {
		b.updater = NewUpdateManager(b.contract, b.httpClient)
		b.updater.StartAutoCheck()
	}
	return b.updater
}

func registerUpdateRoutes(api gin.IRouter, b *Bridge) {
	if api == nil || b == nil {
		return
	}
	mgr := b.ensureUpdateManager()

	api.GET("/yundashi/update/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": mgr.Snapshot(), "msg": "ok"})
	})

	api.POST("/yundashi/update/check", func(c *gin.Context) {
		snap, err := mgr.Check(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"code": 0, "data": snap, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": snap, "msg": "ok"})
	})

	api.POST("/yundashi/update/download", func(c *gin.Context) {
		snap := mgr.Snapshot()
		if snap.Phase != UpdatePhaseDownloading && snap.Phase != UpdatePhaseReady {
			go func() {
				_, _ = mgr.Download(context.Background())
			}()
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": mgr.Snapshot(), "msg": "ok"})
	})

	api.POST("/yundashi/update/install", func(c *gin.Context) {
		snap, msg, err := mgr.Install(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "data": snap, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": snap, "msg": msg})
	})
}
