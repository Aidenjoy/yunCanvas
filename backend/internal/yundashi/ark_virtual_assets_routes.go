package yundashi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

func arkErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errArkUnauthenticated) {
		return "请先登录账号后再使用方舟素材库"
	}
	if errors.Is(err, errArkNotFound) {
		return "方舟素材不存在，请重新提交审核"
	}
	msg := strings.TrimSpace(err.Error())
	lower := strings.ToLower(msg)
	for _, prefix := range []string{"bad request:", "bad request", "unauthenticated:", "unauthenticated"} {
		if strings.HasPrefix(lower, prefix) {
			msg = strings.TrimSpace(msg[len(prefix):])
			break
		}
	}
	if msg == "" {
		return "请求参数有误"
	}
	return msg
}

func registerArkVirtualAssetRoutes(api gin.IRouter, b *Bridge) {
	api.POST("/yundashi/ark/assets/sync", func(c *gin.Context) {
		var req syncVirtualArkAssetRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "请求参数格式错误"})
			return
		}
		rec, err := b.SyncVirtualArkAsset(c.Request.Context(), req)
		if err != nil {
			status := arkHTTPStatusForError(err)
			c.JSON(status, gin.H{"code": status, "msg": arkErrorMessage(err)})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": rec, "msg": "ok"})
	})

	api.GET("/yundashi/ark/assets/status", func(c *gin.Context) {
		rec, err := b.GetArkVirtualAssetStatus(c.Request.Context(), c.Query("id"))
		if err != nil {
			status := arkHTTPStatusForError(err)
			c.JSON(status, gin.H{"code": status, "msg": arkErrorMessage(err)})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": rec, "msg": "ok"})
	})

	api.GET("/yundashi/ark/assets/list", func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "50"))
		refresh := strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true") || c.Query("refresh") == "1"
		verifyActive := strings.EqualFold(strings.TrimSpace(c.Query("verifyActive")), "true") || c.Query("verifyActive") == "1"
		if refresh {
			_ = b.RefreshProcessingArkVirtualAssets(c.Request.Context())
		}
		if verifyActive {
			_ = b.VerifyActiveArkVirtualAssets(c.Request.Context())
		}
		items, err := b.ListArkVirtualAssets(c.Request.Context(), page, pageSize)
		if err != nil {
			status := arkHTTPStatusForError(err)
			c.JSON(status, gin.H{"code": status, "msg": arkErrorMessage(err)})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"items": items}, "msg": "ok"})
	})

	api.DELETE("/yundashi/ark/assets/:id", func(c *gin.Context) {
		if !b.isAuthenticated() {
			c.JSON(http.StatusUnauthorized, gin.H{"code": http.StatusUnauthorized, "msg": "请先登录账号后再使用方舟素材库"})
			return
		}
		deleted := b.deleteArkRecordByAssetID(b.currentUserID(), c.Param("id"))
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"deleted": deleted}, "msg": "ok"})
	})
}
