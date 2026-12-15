package middleware

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"gin-fast/app/global/app"
	"gin-fast/app/utils/common"
)

// gin context 存取键
const (
	RequestIDKey     = "request_id"
	RequestLoggerKey = "request_logger"
)

// RequestIDMiddleware 请求唯一标识中间件，须最先注册（早于 CustomRecovery 与一切路由）：
//   - 优先透传上游 X-Request-Id 头，否则生成 12 位 hex 标识，写入响应头 X-Request-Id；
//   - 构建携带 request_id 与 api(方法+路径) 字段的请求级 zap logger 存入 gin context，
//     Common.Fail/FailAndAbort、CustomRecovery 等经 GetRequestLogger 取用，
//     错误日志即可按 request_id 定位到具体 API 请求；
//   - c.Next() 之后落一行 INFO 访问日志（状态码/耗时/来源IP/登录用户ID），
//     与错误行同 request_id，可在日志中串联一次请求的完整轨迹。
func RequestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()

		requestID := strings.TrimSpace(c.GetHeader("X-Request-Id"))
		if requestID == "" {
			requestID = strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		} else if len(requestID) > 64 {
			requestID = requestID[:64]
		}
		c.Set(RequestIDKey, requestID)
		c.Writer.Header().Set("X-Request-Id", requestID)

		// api 字段取真实请求路径（未匹配路由的 404 也如实记录）
		c.Set(RequestLoggerKey, app.ZapLog.With(
			zap.String("request_id", requestID),
			zap.String("api", c.Request.Method+" "+c.Request.URL.Path),
		))

		c.Next()

		fields := []zap.Field{
			zap.Int("status", c.Writer.Status()),
			zap.String("latency", time.Since(start).String()),
			zap.String("ip", c.ClientIP()),
		}
		if userID := common.GetCurrentUserID(c); userID > 0 {
			fields = append(fields, zap.Uint("user_id", userID))
		}
		GetRequestLogger(c).Info("请求完成", fields...)
	}
}

// GetRequestID 从 gin context 获取请求唯一标识，未注册中间件时返回空串
func GetRequestID(c *gin.Context) string {
	return c.GetString(RequestIDKey)
}

// GetRequestLogger 获取请求级 zap logger（自带 request_id/api 字段），
// 未注册 RequestIDMiddleware 时回落全局 app.ZapLog，兼容后台任务等无请求语境调用
func GetRequestLogger(c *gin.Context) *zap.Logger {
	if v, ok := c.Get(RequestLoggerKey); ok {
		if logger, ok := v.(*zap.Logger); ok {
			return logger
		}
	}
	return app.ZapLog
}
