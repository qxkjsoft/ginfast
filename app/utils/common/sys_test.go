package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKeepLettersPathAndUnderscoreLower(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		// 保留下划线（与 KeepLettersAndPathLower 的关键差异）
		{"下划线保留", "sys_demo", "sys_demo"},
		{"路径+下划线", "Test/Admin_Foo", "test/admin_foo"},
		// 路径规范化行为与 KeepLettersAndPathLower 一致
		{"纯路径大小写", "Test/Admin", "test/admin"},
		{"合并连续斜杠", "//a//b//", "a/b"},
		{"仅斜杠", "/", ""},
		// 非法字符剥离
		{"剥离非法字符", "sys-demo 01!", "sysdemo"},
		{"空串", "", ""},
		{"仅非法字符", "-!*@", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, KeepLettersPathAndUnderscoreLower(tt.in))
		})
	}
}

// TestIsSelfServiceAPI 验证登录后必调的接口无需角色菜单授权即可访问，
// 且白名单按路径+方法精确匹配，避免同路径其他方法被误放行
func TestIsSelfServiceAPI(t *testing.T) {
	assert.True(t, IsSelfServiceAPI("/api/users/profile", "GET"))
	assert.True(t, IsSelfServiceAPI("/api/users/logout", "POST"))
	assert.True(t, IsSelfServiceAPI("/api/sysMenu/getRouters", "GET"), "登录后拉取路由不应依赖角色菜单授权")
	assert.True(t, IsSelfServiceAPI("/api/sysDict/getAllDicts", "GET"), "登录后初始化字典不应依赖角色菜单授权")

	// 方法不匹配时不放行
	assert.False(t, IsSelfServiceAPI("/api/sysMenu/getRouters", "POST"))
	assert.False(t, IsSelfServiceAPI("/api/sysDict/getAllDicts", "POST"))
	// 未列入白名单的接口仍需鉴权
	assert.False(t, IsSelfServiceAPI("/api/users/list", "GET"))
}
