package controllers

import (
	"encoding/json"
	"errors"
	"fmt"
	"gin-fast/app/global/app"
	"gin-fast/app/models"
	"gin-fast/app/service"
	"gin-fast/app/utils/common"
	"gin-fast/app/utils/tenanthelper"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// tenantManagementMenuPaths 多租户关闭时需从下发菜单中剔除的租户管理入口路径
// （对应 sys_menu 种子记录"租户管理"，其下按钮为 type=3 本就不在下发范围内）
var tenantManagementMenuPaths = map[string]struct{}{"/system/systenant": {}}

// SysMenuController 系统菜单控制器
// @Summary 系统菜单管理API
// @Description 系统菜单管理相关接口
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Router /sysMenu [get]
type SysMenuController struct {
	Common
	menuService   *service.SysMenuService
	CasbinService *service.PermissionService
}

// NewSysMenuController 创建新的系统菜单控制器实例
func NewSysMenuController() *SysMenuController {
	return &SysMenuController{
		Common:        Common{},
		menuService:   service.NewSysMenuService(),
		CasbinService: service.NewPermissionService(),
	}
}

// GetRouters 获取当前用户有权限的菜单数据不含按钮
// @Summary 获取当前用户有权限的菜单数据
// @Description 获取当前用户有权限的菜单数据，不包含按钮
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Success 200 {object} map[string]interface{} "成功返回菜单列表"
// @Failure 401 {object} map[string]interface{} "用户未登录"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/getRouters [get]
// @Security ApiKeyAuth
func (sm *SysMenuController) GetRouters(c *gin.Context) {
	// 从上下文中获取用户ID
	claims := common.GetClaims(c)
	if claims == nil {
		sm.FailAndAbort(c, "用户未登录", nil)
	}

	// 不检查权限的用户（notcheckuser 或 initadmin 超管初始化用户）直接返回所有菜单
	needCheckPermission := !common.IsSkipAuthUser(claims.UserID)

	// 用户归属租户ID（sys_users.tenant_id）：0 为全局用户，其菜单权限在所有租户上下文均有效，
	// 不受租户菜单权限过滤限制
	var userTenantID uint

	var menuList models.SysMenuList
	var err error

	if !needCheckPermission {
		// 不需要检查权限，直接返回所有菜单数据（不含按钮）
		err = menuList.Find(c, func(db *gorm.DB) *gorm.DB {
			return db.Where("disable = ?", 0).
				Where("type = 1 or type = 2") // 只返回目录和菜单，不返回按钮
		})
		if err != nil {
			sm.FailAndAbort(c, "获取菜单失败", err)
			return
		}
	} else {

		user := models.NewUser()
		err := user.Find(c, func(db *gorm.DB) *gorm.DB {
			return db.Select("id,tenant_id").Where("id = ?", claims.UserID)
		})
		if err != nil {
			sm.FailAndAbort(c, "获取用户失败", err)
			return
		}
		userTenantID = user.TenantID
		// 需要检查权限，按原有逻辑处理
		sysUserRoleList := models.NewSysUserRoleList()
		err = sysUserRoleList.Find(c, func(d *gorm.DB) *gorm.DB {
			if user.TenantID == 0 {
				return d.Where("user_id = ?", claims.UserID)
			} else {
				// 非全局租户，根据登录的租户ID筛选角色
				subQuery := app.DB().WithContext(c).Table("sys_role").Where("tenant_id = ?", claims.TenantID).Select("id")
				return d.Where("user_id = ? and role_id in (?)", claims.UserID, subQuery)
			}
		})
		if err != nil {
			sm.FailAndAbort(c, "获取用户角色失败", err)
			return
		}

		if sysUserRoleList.IsEmpty() {
			sm.FailAndAbort(c, "用户未分配角色", nil)
			return
		}
		roleIds := sysUserRoleList.Map(func(sur *models.SysUserRole) uint {
			return sur.RoleID
		})

		// 获取角色及其所有祖先角色ID
		allRoleIds, err := sm.menuService.GetAllAncestorRoleIDs(c, roleIds)
		if err != nil {
			sm.FailAndAbort(c, "获取角色祖先失败", err)
			return
		}

		err = menuList.Find(c, func(db *gorm.DB) *gorm.DB {
			return db.Where("disable = ?", 0).
				// 只返回目录和菜单，不返回按钮
				Where("type = 1 or type = 2").
				Where("id in (?)", app.DB().WithContext(c).Model(&models.SysRoleMenu{}).Where("role_id in (?)", allRoleIds).Select("menu_id"))
		})
		if err != nil {
			sm.FailAndAbort(c, "获取菜单失败", err)
			return
		}
	}

	// 多租户关闭时，下发的菜单中剔除租户管理入口（该功能在单体模式下停用）
	if !tenanthelper.MultiTenantEnabled() {
		filtered := make(models.SysMenuList, 0, len(menuList))
		for _, menu := range menuList {
			if _, ok := tenantManagementMenuPaths[menu.Path]; !ok {
				filtered = append(filtered, menu)
			}
		}
		menuList = filtered
	}

	// 租户绑定用户（sys_users.tenant_id>0）且其当前操作租户开启了菜单权限过滤时，左侧导航
	// 同样按当前操作租户（claims.TenantID）的套餐收窄（与 GetMenuList 过滤口径一致）；
	// 免检用户与全局用户（tenant_id=0，其菜单权限在所有租户上下文有效）不受租户过滤限制
	if needCheckPermission && userTenantID > 0 && claims.TenantID > 0 && tenanthelper.MultiTenantEnabled() {
		tenant := models.NewTenant()
		if err := tenant.Find(c, func(db *gorm.DB) *gorm.DB {
			return db.Where("id = ?", claims.TenantID)
		}); err != nil {
			sm.FailAndAbort(c, "获取租户信息失败", err)
			return
		}
		if tenant.MenuFilterEnabled {
			menuIDSet := make(map[uint]struct{})
			for _, id := range tenant.MenuPermissionIDs() {
				menuIDSet[id] = struct{}{}
			}
			filtered := make(models.SysMenuList, 0, len(menuList))
			for _, menu := range menuList {
				if _, ok := menuIDSet[menu.ID]; ok {
					filtered = append(filtered, menu)
				}
			}
			menuList = filtered
		}
	}

	if !menuList.IsEmpty() {
		// 角色授权时若只勾选了子菜单而未勾选其父级目录，下发数据会缺失父节点，
		// BuildTree 会把这类节点当作"独立节点"丢弃，导致导航不显示已授权的菜单。
		// 此处逐级补齐祖先节点（仅目录/菜单，不补按钮），只补结构容器，不扩大接口权限。
		if menuList, err = fillAncestorMenus(c, menuList); err != nil {
			sm.FailAndAbort(c, "获取父级菜单失败", err)
			return
		}
	}

	if !menuList.IsEmpty() {
		menuList = menuList.BuildTree().TreeSort()
	}

	sm.Success(c, menuList)
}

// fillAncestorMenus 补全菜单集合中缺失的祖先节点。
// 返回的列表可能包含原列表中没有的目录节点，用于保证 BuildTree 能完整挂载子树。
func fillAncestorMenus(c *gin.Context, list models.SysMenuList) (models.SysMenuList, error) {
	if list.IsEmpty() {
		return list, nil
	}

	exists := make(map[uint]struct{}, len(list))
	walking := make(map[uint]struct{})
	for _, menu := range list {
		exists[menu.ID] = struct{}{}
		if menu.ParentID != 0 {
			walking[menu.ParentID] = struct{}{}
		}
	}

	for len(walking) > 0 {
		missing := make([]uint, 0, len(walking))
		for parentID := range walking {
			if _, ok := exists[parentID]; !ok {
				missing = append(missing, parentID)
			}
		}
		// 所有父节点都已在列表中，补全完成
		if len(missing) == 0 {
			return list, nil
		}

		var parents models.SysMenuList
		if err := parents.Find(c, func(db *gorm.DB) *gorm.DB {
			return db.Where("disable = ?", 0).
				Where("type = 1 or type = 2").
				Where("id in ?", missing)
		}); err != nil {
			return list, err
		}

		walking = make(map[uint]struct{})
		for _, parent := range parents {
			exists[parent.ID] = struct{}{}
			list = append(list, parent)
			if parent.ParentID != 0 {
				walking[parent.ParentID] = struct{}{}
			}
		}
	}

	return list, nil
}

// GetMenuList 获取完整的菜单列表
// @Summary 获取完整的菜单列表
// @Description 获取系统中所有菜单列表，根据当前登录用户的租户权限过滤
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Success 200 {object} map[string]interface{} "成功返回菜单列表"
// @Failure 401 {object} map[string]interface{} "用户未登录"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/getMenuList [get]
// @Security ApiKeyAuth
func (sm *SysMenuController) GetMenuList(c *gin.Context) {

	menuList := models.NewSysMenuList()
	var err error

	// 获取当前用户的租户ID
	tenantID := common.GetCurrentTenantID(c)
	// 多租户关闭时不按租户菜单权限过滤，返回全部菜单（单体模式）
	if !tenanthelper.MultiTenantEnabled() {
		tenantID = 0
	}

	// 免检用户（notcheckuser/initadmin）与全局用户（sys_users.tenant_id=0，其菜单权限
	// 在所有租户上下文均有效）不受租户菜单权限过滤限制
	if tenantID > 0 {
		claims := common.GetClaims(c)
		if claims == nil || common.IsSkipAuthUser(claims.UserID) {
			tenantID = 0
		} else {
			user := models.NewUser()
			err = user.Find(c, func(db *gorm.DB) *gorm.DB {
				return db.Select("id,tenant_id").Where("id = ?", claims.UserID)
			})
			if err != nil {
				sm.FailAndAbort(c, "获取用户信息失败", err)
				return
			}
			if user.TenantID == 0 {
				tenantID = 0
			}
		}
	}

	// 如果有租户ID，读取租户的菜单权限过滤开关；开启时按菜单权限过滤，关闭则不限制
	tenantFilter := false
	var menuIDs []uint
	if tenantID > 0 {
		// 查询租户信息，获取菜单权限配置
		tenant := models.NewTenant()
		err = tenant.Find(c, func(db *gorm.DB) *gorm.DB {
			return db.Where("id = ?", tenantID)
		})
		if err != nil {
			sm.FailAndAbort(c, "获取租户信息失败", err)
			return
		}
		if tenant.MenuFilterEnabled {
			tenantFilter = true
			menuIDs = tenant.MenuPermissionIDs()
		}
	}

	if tenantFilter {
		// 如果有菜单权限，则只返回匹配的菜单
		if len(menuIDs) > 0 {
			err = menuList.Find(c, func(db *gorm.DB) *gorm.DB {
				return db.Preload("Apis").Where("id in (?)", menuIDs)
			})
		} else {
			// 开启过滤但未配置菜单权限，返回空列表
			err = nil
		}
	} else {
		// 没有租户ID或租户关闭了菜单权限过滤，返回所有菜单
		err = menuList.Find(c, func(db *gorm.DB) *gorm.DB {
			return db.Preload("Apis")
		})
	}

	if err != nil {
		sm.FailAndAbort(c, "获取菜单失败", err)
		return
	}

	if !menuList.IsEmpty() {
		menuList = menuList.BuildTree().TreeSort()
	}

	sm.Success(c, menuList)
}

// Add 新增菜单
// @Summary 新增菜单
// @Description 创建新菜单
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param menu body models.SysMenuAddRequest true "菜单信息"
// @Success 200 {object} map[string]interface{} "菜单创建成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/add [post]
// @Security ApiKeyAuth
func (sm *SysMenuController) Add(c *gin.Context) {
	var req models.SysMenuAddRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}
	if req.Type == 3 && req.ParentID == 0 {
		sm.FailAndAbort(c, "请选择父级菜单", nil)
	}
	if req.Type == 1 || req.Type == 2 {
		// 检查菜单名称是否已存在
		existMenu := models.NewSysMenu()
		err := existMenu.Find(c, func(d *gorm.DB) *gorm.DB {
			return d.Where("name = ?", req.Name)
		})
		if err != nil {
			sm.FailAndAbort(c, "检查菜单名称失败", err)
		}
		if !existMenu.IsEmpty() {
			sm.FailAndAbort(c, "菜单名称已存在", nil)
		}

		// 检查路由路径是否已存在（非空时才检查）
		if req.Path != "" {
			existPath := models.NewSysMenu()
			err = existPath.Find(c, func(d *gorm.DB) *gorm.DB {
				return d.Where("path = ?", req.Path)
			})
			if err != nil {
				sm.FailAndAbort(c, "检查路由路径失败", err)
			}
			if !existPath.IsEmpty() {
				sm.FailAndAbort(c, "路由路径已存在", nil)
			}
		}
	}

	// 如果是按钮类型，检查Permission是否重复
	if req.Type == 3 && req.Permission != "" {
		existPermission := models.NewSysMenu()
		err := existPermission.Find(c, func(d *gorm.DB) *gorm.DB {
			return d.Where("permission = ? AND type = 3", req.Permission)
		})
		if err != nil {
			sm.FailAndAbort(c, "检查按钮权限标识失败", err)
		}
		if !existPermission.IsEmpty() {
			sm.FailAndAbort(c, "按钮权限标识已存在", nil)
		}
	}

	// 如果指定了父级ID，检查父级菜单是否存在
	if req.ParentID > 0 {
		parentMenu := models.NewSysMenu()
		err := parentMenu.Find(c, func(d *gorm.DB) *gorm.DB {
			return d.Where("id = ?", req.ParentID)
		})
		if err != nil {
			sm.FailAndAbort(c, "检查父级菜单失败", err)
		}
		if parentMenu.IsEmpty() {
			sm.FailAndAbort(c, "父级菜单不存在", nil, 404)
		}

		// 根据父级类型和当前类型进行权限检查
		switch parentMenu.Type {
		case 1: // 父级是目录
			if req.Type != 1 && req.Type != 2 {
				sm.FailAndAbort(c, "目录下只能添加目录或菜单", nil)
			}
		case 2: // 父级是菜单
			if req.Type != 3 {
				sm.FailAndAbort(c, "菜单下只能添加按钮", nil)
			}
		case 3: // 父级是按钮
			sm.FailAndAbort(c, "按钮下不能添加子项", nil)
		default:
			sm.FailAndAbort(c, "未知的父级菜单类型", nil)
		}
	}

	// 创建菜单
	menu := models.NewSysMenu()
	menu.ParentID = req.ParentID
	menu.Path = req.Path
	menu.Name = req.Name
	menu.Component = req.Component
	menu.Title = req.Title
	menu.IsFull = req.IsFull
	menu.Hide = req.Hide
	menu.Disable = req.Disable
	menu.KeepAlive = req.KeepAlive
	menu.Affix = req.Affix
	menu.Redirect = req.Redirect
	menu.IsLink = req.IsLink
	menu.Link = req.Link
	menu.Iframe = req.Iframe
	menu.SvgIcon = req.SvgIcon
	menu.Icon = req.Icon
	menu.Sort = req.Sort
	menu.Type = req.Type
	menu.Permission = req.Permission

	err := app.DB().WithContext(c).Create(menu).Error
	if err != nil {
		sm.FailAndAbort(c, "新增菜单失败", err)
	}

	sm.SuccessWithMessage(c, "菜单创建成功", menu)
}

// Update 更新菜单
// @Summary 更新菜单
// @Description 更新菜单信息
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param menu body models.SysMenuUpdateRequest true "菜单信息"
// @Success 200 {object} map[string]interface{} "菜单更新成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/edit [put]
// @Security ApiKeyAuth
func (sm *SysMenuController) Update(c *gin.Context) {
	var req models.SysMenuUpdateRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	// 更新菜单信息
	menu, err := sm.menuService.Update(c, req)
	if err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	sm.SuccessWithMessage(c, "菜单更新成功", menu)
}

// Delete 删除菜单
// @Summary 删除菜单
// @Description 删除菜单信息
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param menu body models.SysMenuDeleteRequest true "菜单删除请求参数"
// @Success 200 {object} map[string]interface{} "菜单删除成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/delete [delete]
// @Security ApiKeyAuth
func (sm *SysMenuController) Delete(c *gin.Context) {
	var req models.SysMenuDeleteRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	// 检查菜单是否存在
	menu := models.NewSysMenu()
	err := menu.Find(c, func(d *gorm.DB) *gorm.DB {
		return d.Where("id = ?", req.ID)
	})
	if err != nil {
		sm.FailAndAbort(c, "查询菜单失败", err)
	}
	if menu.IsEmpty() {
		sm.FailAndAbort(c, "菜单不存在", nil, 404)
	}

	// 检查是否有子菜单
	childMenus := models.NewSysMenuList()
	err = childMenus.Find(c, func(d *gorm.DB) *gorm.DB {
		return d.Where("parent_id = ?", req.ID)
	})
	if err != nil {
		sm.FailAndAbort(c, "检查子菜单失败", err)
	}
	if !childMenus.IsEmpty() {
		sm.FailAndAbort(c, "存在子菜单，无法删除", nil)
	}

	// 检查是否有角色关联此菜单
	var roleMenuCount int64
	err = app.DB().WithContext(c).Model(&models.SysRoleMenu{}).Where("menu_id = ?", req.ID).Count(&roleMenuCount).Error
	if err != nil {
		sm.FailAndAbort(c, "检查角色菜单关联失败", err)
	}
	if roleMenuCount > 0 {
		sm.FailAndAbort(c, "存在角色关联此菜单，无法删除", nil)
	}

	// 收集与该菜单关联的角色ID（正常路径上方已拒绝有角色关联的删除，此处为脏数据兜底：
	// 删除后重算这些角色的 casbin 权限，回收指向已删菜单接口的策略）
	var roleMenus models.SysRoleMenuList
	if err := roleMenus.Find(c, func(d *gorm.DB) *gorm.DB {
		return d.Where("menu_id = ?", req.ID)
	}); err != nil {
		sm.FailAndAbort(c, "查询菜单角色关联失败", err)
	}
	affectedRoleIDs := make([]uint, 0, len(roleMenus))
	seen := make(map[uint]bool, len(roleMenus))
	for _, rm := range roleMenus {
		if !seen[rm.RoleID] {
			seen[rm.RoleID] = true
			affectedRoleIDs = append(affectedRoleIDs, rm.RoleID)
		}
	}

	// 删除菜单和相关数据，与 casbin 策略重算同事务（任一步失败整体回滚；
	// 角色权限重算读取的是本事务删除后的关联状态，已删菜单的接口自然从期望集剔除）
	err = sm.CasbinService.RunWithCasbin(c, func(tx *gorm.DB, ops app.CasbinInterf) error {
		// 删除菜单角色关联（保险起见，虽然上面已经检查过）
		if err := tx.Where("menu_id = ?", req.ID).Delete(&models.SysRoleMenu{}).Error; err != nil {
			return err
		}

		// 软删除菜单
		if err := tx.Where("id = ?", req.ID).Delete(menu).Error; err != nil {
			return err
		}
		// 删除菜单与API的关联
		if err := tx.Where("menu_id = ?", req.ID).Delete(&models.SysMenuApi{}).Error; err != nil {
			return err
		}
		// 逐角色重建 casbin 策略（受影响角色为空时无额外动作，行为与原先一致）
		scoped := sm.CasbinService.Use(ops)
		for _, roleID := range affectedRoleIDs {
			if _, err := scoped.RebuildRolePoliciesInTx(tx, c, roleID); err != nil {
				return err
			}
		}
		return nil
	})

	if err != nil {
		sm.FailAndAbort(c, "删除菜单失败", err)
	}

	sm.SuccessWithMessage(c, "菜单删除成功", nil)
}

// BatchDelete 批量删除菜单
// @Summary 批量删除菜单
// @Description 批量删除菜单及其子孙菜单，需要先检查是否和角色有关联
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param menu body models.SysMenuBatchDeleteRequest true "菜单ID列表"
// @Success 200 {object} map[string]interface{} "菜单批量删除成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/batchDelete [delete]
// @Security ApiKeyAuth
func (sm *SysMenuController) BatchDelete(c *gin.Context) {
	var req models.SysMenuBatchDeleteRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	// 调用service层的BatchDelete方法
	err := sm.menuService.BatchDelete(c, req.MenuIDs)
	if err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	sm.SuccessWithMessage(c, "菜单批量删除成功", nil)
}

// GetByID 根据ID获取菜单信息
// @Summary 根据ID获取菜单信息
// @Description 根据菜单ID获取菜单详细信息
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param id path int true "菜单ID"
// @Success 200 {object} map[string]interface{} "成功返回菜单信息"
// @Failure 400 {object} map[string]interface{} "菜单ID格式错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/{id} [get]
// @Security ApiKeyAuth
func (sm *SysMenuController) GetByID(c *gin.Context) {
	// 获取路径参数
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		sm.FailAndAbort(c, "菜单ID格式错误", err)
	}

	// 查询菜单信息
	menu := models.NewSysMenu()
	err = menu.Find(c, func(d *gorm.DB) *gorm.DB {
		return d.Where("id = ?", uint(id))
	})
	if err != nil {
		sm.FailAndAbort(c, "查询菜单失败", err)
	}
	if menu.IsEmpty() {
		sm.FailAndAbort(c, "菜单不存在", nil, 404)
	}

	sm.Success(c, menu)
}

// GetMenuApiIds 根据menuId查询api_id集合
// @Summary 根据菜单ID获取API ID集合
// @Description 根据菜单ID获取该菜单关联的API ID集合
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param id path int true "菜单ID"
// @Success 200 {object} map[string]interface{} "成功返回API ID集合"
// @Failure 400 {object} map[string]interface{} "菜单ID格式错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/apis/{id} [get]
// @Security ApiKeyAuth
func (sm *SysMenuController) GetMenuApiIds(c *gin.Context) {
	// 获取路径参数
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		sm.FailAndAbort(c, "菜单ID格式错误", err)
	}

	// 检查菜单是否存在
	menu := models.NewSysMenu()
	err = menu.Find(c, func(d *gorm.DB) *gorm.DB {
		return d.Where("id = ?", uint(id))
	})
	if err != nil {
		sm.FailAndAbort(c, "查询菜单失败", err)
	}
	if menu.IsEmpty() {
		sm.FailAndAbort(c, "菜单不存在", nil, 404)
	}

	// 查询菜单关联的API ID集合
	var apiIds []uint
	err = app.DB().WithContext(c).Model(&models.SysMenuApi{}).Where("menu_id = ?", uint(id)).Pluck("api_id", &apiIds).Error
	if err != nil {
		sm.FailAndAbort(c, "查询菜单API关联失败", err)
	}

	sm.Success(c, apiIds)
}

// SetMenuApis 设置菜单关联的API
// @Summary 为菜单分配API权限
// @Description 为指定菜单分配API权限
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param menuApi body models.SysMenuApiAssignRequest true "菜单API分配请求参数"
// @Success 200 {object} map[string]interface{} "菜单API关联设置成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/setApis [post]
// @Security ApiKeyAuth
func (sm *SysMenuController) SetMenuApis(c *gin.Context) {
	var req models.SysMenuApiAssignRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	// 检查菜单是否存在
	menu := models.NewSysMenu()
	err := menu.Find(c, func(d *gorm.DB) *gorm.DB {
		return d.Where("id = ?", req.MenuID)
	})
	if err != nil {
		sm.FailAndAbort(c, "查询菜单失败", err)
	}
	if menu.IsEmpty() {
		sm.FailAndAbort(c, "菜单不存在", nil, 404)
	}

	// 当ApiIDs不为空时，检查API ID是否存在
	if len(req.ApiIDs) > 0 {
		// 检查API ID是否存在 - 优化为批量查询
		var existingApiCount int64
		err = app.DB().WithContext(c).Model(&models.SysApi{}).Where("id in ?", req.ApiIDs).Count(&existingApiCount).Error
		if err != nil {
			sm.FailAndAbort(c, "查询API失败", err)
		}

		// 验证所有请求的API ID是否都存在
		if int64(len(req.ApiIDs)) != existingApiCount {
			sm.FailAndAbort(c, "存在不存在的API ID", nil)
		}
	}

	// 使用事务处理菜单API关联分配
	err = app.DB().WithContext(c).Transaction(func(tx *gorm.DB) error {
		// 先删除该菜单的所有API关联
		if err := tx.Where("menu_id = ?", req.MenuID).Delete(&models.SysMenuApi{}).Error; err != nil {
			app.ZapLog.Error("删除菜单API关联失败", zap.Error(err), zap.Uint("menuId", req.MenuID))
			return err
		}

		// 当ApiIDs不为空时，批量插入新的菜单API关联
		if len(req.ApiIDs) > 0 {
			// 批量插入新的菜单API关联 - 优化为批量操作
			var menuApis []models.SysMenuApi
			for _, apiID := range req.ApiIDs {
				menuApis = append(menuApis, models.SysMenuApi{
					MenuID: req.MenuID,
					ApiID:  apiID,
				})
			}

			if err := tx.CreateInBatches(menuApis, 100).Error; err != nil {
				app.ZapLog.Error("批量插入菜单API关联失败", zap.Error(err), zap.Uint("menuId", req.MenuID), zap.Any("apiIds", req.ApiIDs))
				return err
			}
		}

		return nil
	})

	if err != nil {
		sm.FailAndAbort(c, "设置菜单API关联失败", err)
	}

	// 调整与菜单关联的角色的API权限
	if err = sm.CasbinService.UpdateRoleApiPermissionsByMenuID(c, req.MenuID); err != nil {
		sm.FailAndAbort(c, "更新角色API权限失败", err)
	}
	// 根据ApiIDs是否为空返回不同的成功消息
	var successMsg string
	if len(req.ApiIDs) == 0 {
		successMsg = "菜单API关联已清空"
	} else {
		successMsg = "设置菜单API关联成功"
	}
	sm.SuccessWithMessage(c, successMsg, nil)
}

// RefreshPermissions 刷新用户权限（菜单管理页「刷新用户权限」按钮）
// @Summary 全量重建 casbin 权限（角色接口权限+用户角色绑定）
// @Description 同一事务内两步：遍历全部角色，按当前「角色勾选菜单→菜单接口绑定」重建每个角色的
// 接口权限，缺失的补上、多余的移除；再按 sys_user_role 全量同步用户-角色绑定（只碰用户侧 g 规则，
// 角色继承不动），修复手工 SQL 建号/授权未写 casbin 的绑定漂移
// @Tags 菜单管理
// @Success 200 {object} map[string]interface{} "roles=逐角色汇总 roleCount=角色数 policyCount=接口权限规则总数 bindingAdded=补建用户角色绑定数 bindingRemoved=清理失效绑定数"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/refreshPermissions [post]
// @Security ApiKeyAuth
func (sm *SysMenuController) RefreshPermissions(c *gin.Context) {
	result, err := sm.CasbinService.RefreshAllRolePermissions(c)
	if err != nil {
		sm.FailAndAbort(c, "刷新用户权限失败", err)
	}
	sm.Success(c, gin.H{
		"roles":          result.Roles,
		"roleCount":      len(result.Roles),
		"policyCount":    result.PolicyCount,
		"bindingAdded":   result.BindingAdded,
		"bindingRemoved": result.BindingRemoved,
	})
}

// Export 导出菜单数据
// @Summary 导出菜单数据
// @Description 根据菜单ID导出菜单及其关联API的数据；includeChildren 为 false 时仅导出勾选的节点本身，默认（未传或 true）包含其所有子级
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param menuIds query []uint true "菜单ID列表"
// @Param includeChildren query bool false "是否包含子级菜单，默认 true"
// @Success 200 {file} file "JSON文件"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/export [get]
// @Security ApiKeyAuth
func (sm *SysMenuController) Export(c *gin.Context) {
	var req models.SysMenuExportRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	// 获取所有需要导出的菜单数据（includeChildren 为 false 时仅导出勾选节点本身，默认包含其所有子级菜单）
	menuList := models.NewSysMenuList()
	err := menuList.Find(c, func(d *gorm.DB) *gorm.DB {
		return d.Preload("Apis")
	})
	if err != nil {
		sm.FailAndAbort(c, "查询菜单数据失败", err)
	}
	if menuList.IsEmpty() {
		sm.FailAndAbort(c, "未找到菜单数据", nil)
	}
	if req.IncludeChildren != nil && !*req.IncludeChildren {
		menuList = menuList.GetMenusByIDs(req.MenuIDs...)
	} else {
		menuList = menuList.GetMenusWithChildern(req.MenuIDs...)
	}
	menuTree := menuList.FixOrphanParentIDs().BuildTree()

	content, err := menuTree.Json()
	if err != nil {
		sm.FailAndAbort(c, "数据序列化失败", err)
	}
	// 设置响应头
	filename := "menu_export_" + time.Now().Format("20060102150405") + ".json"
	c.Header("Content-Type", "application/json")
	c.Header("Content-Disposition", "attachment; filename="+filename)
	c.Header("Content-Transfer-Encoding", "binary")
	c.Header("Cache-Control", "no-cache")

	// 返回
	c.String(http.StatusOK, content)
}

// Import 导入菜单数据
// @Summary 导入菜单数据
// @Description 导入前端上传的菜单JSON文件数据
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param file formData file true "菜单JSON文件"
// @Success 200 {object} map[string]interface{} "菜单导入成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/import [post]
// @Security ApiKeyAuth
func (sm *SysMenuController) Import(c *gin.Context) {
	// 从表单中获取上传的文件
	file, err := c.FormFile("file")
	if err != nil {
		sm.FailAndAbort(c, "获取上传文件失败", err)
	}

	// 打开文件
	src, err := file.Open()
	if err != nil {
		sm.FailAndAbort(c, "打开文件失败", err)
	}
	defer src.Close()

	// 读取文件内容（io.ReadAll 循环读满，单次 Read 不保证读全）
	content, err := io.ReadAll(src)
	if err != nil {
		sm.FailAndAbort(c, "读取文件内容失败", err)
	}

	// 解析JSON数据
	var menuList models.SysMenuList
	err = json.Unmarshal(content, &menuList)
	if err != nil {
		sm.FailAndAbort(c, "解析JSON数据失败", err)
	}

	if menuList.IsEmpty() {
		sm.FailAndAbort(c, "JSON数据为空", nil)
	}

	// 获取当前用户ID
	currentUserID := common.GetCurrentUserID(c)
	if currentUserID == 0 {
		sm.FailAndAbort(c, "获取当前用户ID失败", nil)
	}

	// 读取覆盖模式参数
	overwrite := c.PostForm("overwrite") == "true"

	// 调用service层的Import方法
	result, err := sm.menuService.Import(c, menuList, currentUserID, overwrite)
	if err != nil {
		sm.FailAndAbort(c, err.Error(), err)
		return
	}

	sm.SuccessWithMessage(c, fmt.Sprintf("成功导入 %d 个菜单，%d 个API", result.TotalMenus, result.TotalApis), result)
}

// Backup 备份菜单数据
// @Summary 备份菜单数据
// @Description 将当前菜单（含关联API）以JSON格式备份到服务器 resource/database/menu_backup 目录，文件名按时间生成；请求体传 menuIds 时仅备份勾选菜单及其子级与父级链，为空时备份全部
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param menuIds body models.SysMenuBackupRequest false "菜单ID列表，为空时备份全部"
// @Success 200 {object} map[string]interface{} "备份成功，返回文件名和菜单数量"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/backup [post]
// @Security ApiKeyAuth
func (sm *SysMenuController) Backup(c *gin.Context) {
	// 请求体可选：无 body 或 menuIds 为空时备份全部菜单
	var req models.SysMenuBackupRequest
	if err := req.Validate(c); err != nil && !errors.Is(err, io.EOF) {
		sm.FailAndAbort(c, err.Error(), err)
		return
	}

	result, err := sm.menuService.Backup(c, req.MenuIDs)
	if err != nil {
		sm.FailAndAbort(c, err.Error(), err)
		return
	}

	sm.SuccessWithMessage(c, fmt.Sprintf("备份成功，共备份 %d 个菜单", result.MenuCount), result)
}

// BackupList 获取菜单备份文件列表
// @Summary 获取菜单备份文件列表
// @Description 获取服务器备份目录下的菜单备份文件列表，按时间倒序
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Success 200 {object} map[string]interface{} "返回备份文件列表"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/backupList [get]
// @Security ApiKeyAuth
func (sm *SysMenuController) BackupList(c *gin.Context) {
	result, err := sm.menuService.BackupList()
	if err != nil {
		sm.FailAndAbort(c, err.Error(), err)
		return
	}

	sm.SuccessWithMessage(c, "获取备份文件列表成功", result)
}

// DeleteBackup 删除菜单备份文件
// @Summary 删除菜单备份文件
// @Description 删除服务器备份目录下的指定菜单备份文件；至少保留一个备份文件，目录下仅剩一个时不允许删除
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param filename body string true "备份文件名"
// @Success 200 {object} map[string]interface{} "删除成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/backupDelete [post]
// @Security ApiKeyAuth
func (sm *SysMenuController) DeleteBackup(c *gin.Context) {
	var req models.SysMenuBackupDeleteRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	if err := sm.menuService.DeleteBackup(req.Filename); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
		return
	}

	sm.SuccessWithMessage(c, "备份文件删除成功", nil)
}

// Restore 恢复菜单数据
// @Summary 从备份文件恢复菜单数据
// @Description 清空现有全部菜单后，从服务器备份目录下的指定备份文件完全恢复；角色的菜单授权按业务标识自动重新挂载
// @Tags 菜单管理
// @Accept json
// @Produce json
// @Param filename body string true "备份文件名"
// @Success 200 {object} map[string]interface{} "恢复成功"
// @Failure 400 {object} map[string]interface{} "请求参数错误"
// @Failure 500 {object} map[string]interface{} "服务器内部错误"
// @Router /sysMenu/restore [post]
// @Security ApiKeyAuth
func (sm *SysMenuController) Restore(c *gin.Context) {
	var req models.SysMenuRestoreRequest
	if err := req.Validate(c); err != nil {
		sm.FailAndAbort(c, err.Error(), err)
	}

	// 获取当前用户ID
	currentUserID := common.GetCurrentUserID(c)
	if currentUserID == 0 {
		sm.FailAndAbort(c, "获取当前用户ID失败", nil)
	}

	result, err := sm.menuService.Restore(c, req.Filename, currentUserID)
	if err != nil {
		sm.FailAndAbort(c, err.Error(), err)
		return
	}

	sm.SuccessWithMessage(c, fmt.Sprintf("恢复成功，共重建 %d 个菜单、%d 个API，重挂 %d 条角色授权",
		result.TotalMenus, result.TotalApis, result.RestoredRoleMenus), result)
}
