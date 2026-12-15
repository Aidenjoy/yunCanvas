package yundashi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

type ArkAccessKey struct {
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}

func (b *Bridge) GetArkAccessKey(ctx context.Context, tokenID int) (*ArkAccessKey, error) {
	if !b.isAuthenticated() {
		return nil, errors.New("unauthenticated")
	}
	if tokenID <= 0 {
		return nil, errors.New("invalid token id")
	}
	reqPath := "/api/token/" + strconv.Itoa(tokenID) + "/access-key"
	resp, err := b.doUserAuthRequest(ctx, http.MethodPost, reqPath, "application/json", []byte("{}"))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("unauthenticated")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("utoken %s returned %d: %s", reqPath, resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	var env struct {
		Success bool         `json:"success"`
		Message string       `json:"message"`
		Data    ArkAccessKey `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return nil, err
	}
	if !env.Success || env.Data.AccessKey == "" {
		return nil, fmt.Errorf("utoken %s failed: %s", reqPath, env.Message)
	}
	return &env.Data, nil
}

func (b *Bridge) ProxyArkAction(ctx context.Context, action string, body []byte) (int, string, []byte, error) {
	if !b.isAuthenticated() {
		return http.StatusUnauthorized, "application/json", []byte(`{"error":"unauthenticated"}`), nil
	}
	action = strings.TrimSpace(action)
	if action == "" {
		return http.StatusBadRequest, "application/json", []byte(`{"error":"missing Action"}`), nil
	}
	reqPath := "/api/desktop-auth/ark/action?Action=" + url.QueryEscape(action) + "&Version=2024-01-01"
	var resp *http.Response
	var err error
	if token := b.desktopToken(); token != "" {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, b.utokenURL(reqPath), bytes.NewReader(body))
		if reqErr != nil {
			return 0, "", nil, reqErr
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err = b.tokenHTTPClient().Do(req)
	} else {
		resp, err = b.doUserAuthRequest(ctx, http.MethodPost, reqPath, "application/json", body)
	}
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, "", nil, err
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	return resp.StatusCode, ct, raw, nil
}

func registerArkAssetRoutes(api gin.IRouter, b *Bridge) {
	api.GET("/yundashi/ark/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"code": 0,
			"data": gin.H{
				"enabled":       true,
				"authenticated": b.isAuthenticated(),
			},
			"msg": "ok",
		})
	})

	api.POST("/yundashi/ark/action", func(c *gin.Context) {
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, 4<<20))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": err.Error()})
			return
		}
		status, ct, raw, err := b.ProxyArkAction(c.Request.Context(), c.Query("Action"), body)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		c.Data(status, ct, raw)
	})

	registerArkVirtualAssetRoutes(api, b)
}
