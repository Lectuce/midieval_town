package handler

import (
	"cybertown/internal/game/memory"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

func PlayerMemoriesHandler(s *memory.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if s == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "记忆服务尚未启用"})
			return
		}
		query := strings.TrimSpace(c.Query("q"))
		if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 256 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "查询内容不能超过256字"})
			return
		}
		before := int64(0)
		if raw := c.Query("before"); raw != "" {
			var err error
			before, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || before < 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "无效的记忆游标"})
				return
			}
		}
		// Same fixed single-player identity as existing game handlers. Never accept
		// NPC IDs or another player's scope from query parameters.
		scope := memory.Scope{WorldID: "town-1", PlayerID: "player-1", Kind: "player", OwnerID: "player-1"}
		var result memory.Result
		var err error
		if query != "" {
			result, err = s.Recall(c.Request.Context(), scope, query, 10)
		} else {
			result.Entries, err = memory.Recent(c.Request.Context(), s.DB, scope, before, 20)
			result.Mode = "recent"
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "暂时无法读取记忆"})
			return
		}
		next := int64(0)
		if query == "" && len(result.Entries) == 20 {
			next = result.Entries[len(result.Entries)-1].ID
		}
		c.JSON(http.StatusOK, gin.H{"memories": result.Entries, "mode": result.Mode, "next_before": next})
	}
}
