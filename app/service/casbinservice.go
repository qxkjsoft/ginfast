package service

import (
	"context"
	"gin-fast/app/global/app"
	"gin-fast/app/models"
	"gin-fast/app/utils/casbinhelper"
	"gin-fast/app/utils/common"
	"strconv"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

type PermissionService struct{}

// NewPermissionService 创建权限服务
func NewPermissionService() *PermissionService {
	return &PermissionService{}
}

// getDomain 获取当前租户的Casbin域
func getDomain(c context.Context) []string {
	tenantID := common.GetCurrentTenantID(common.TryConvertToGinContext(c))
	if tenantID == 0 {
		return nil
	}
	return []string{app.CasbinV2.PrefixDomain(tenantID)}
}

// handleTenantID 处理租户ID：显式传非0用之，显式传0表示全局租户(nil)，缺省取当前登录用户所处租户
func handleTenantID(c context.Context, tenantID ...uint) []string {
	if len(tenantID) > 0 {
		if tenantID[0] == 0 {
			return nil
		}
		return []string{app.CasbinV2.PrefixDomain(tenantID[0])}
	}
	return getDomain(c)
}

// deleteRoleApis 删除角色的所有权限
// ops 为策略操作目标：全局 enforcer（app.CasbinV2）或 RunWithCasbin 事务闭包内的事务视图
func deleteRoleApis(ops app.CasbinInterf, c context.Context, roleID uint, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)

	// 删除该角色的所有权限（失败必须返回错误，保证事务回滚语义）
	return ops.RemoveAllPoliciesForRole(roleID, domain...)
}

// addPoliciesForRole 为角色分配资源权限，原有权限会被清除
func addPoliciesForRole(ops app.CasbinInterf, c context.Context, roleID uint, sysapilist models.SysApiList, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)

	// 删除该角色的所有权限（失败必须返回错误，保证事务回滚语义）
	if err := ops.RemoveAllPoliciesForRole(roleID, domain...); err != nil {
		return err
	}
	// 如果有API权限，则添加到casbin
	if sysapilist.IsEmpty() {
		return nil
	}
	// 构建权限策略列表
	var policies [][]string
	for _, api := range sysapilist {
		// 处理路径中的参数，将 :roleId 等参数转换为 *
		path := api.Path
		// 使用正则表达式替换路径参数为通配符 *
		//path = common.ConvertPathToWildcard(path)

		// 构建策略：[obj, act]
		policy := []string{path, api.Method}
		policies = append(policies, policy)
	}
	// 对policies进行去重处理（按obj和act）
	policyMap := make(map[string]bool)
	var deduplicatedPolicies [][]string
	for _, policy := range policies {
		key := policy[0] + "|" + policy[1]
		if !policyMap[key] {
			policyMap[key] = true
			deduplicatedPolicies = append(deduplicatedPolicies, policy)
		}
	}
	// 批量添加权限策略
	return ops.AddPoliciesForRole(roleID, deduplicatedPolicies, domain...)
}

// addRoleInheritance 添加角色继承关系
func addRoleInheritance(ops app.CasbinInterf, c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)

	// 检查角色是否已继承自父角色
	if roleID == parentRoleID || parentRoleID == 0 {
		app.ZapLog.Warn("child role ID cannot be equal to parent role ID or parent role ID is 0")
		return nil
	}

	// 添加角色继承关系
	return ops.AddRoleInheritance(roleID, parentRoleID, domain...)
}

// editRoleInheritance 编辑角色继承关系
func editRoleInheritance(ops app.CasbinInterf, c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)

	if roleID == parentRoleID {
		app.ZapLog.Warn("child role ID cannot be equal to parent role ID")
		return nil
	}
	// 删除角色的所有继承关系
	if err := ops.DeleteRoleInheritance(roleID, 0, domain...); err != nil {
		return err
	}
	if parentRoleID > 0 {
		// 添加角色继承关系
		if err := ops.AddRoleInheritance(roleID, parentRoleID, domain...); err != nil {
			return err
		}
	}
	return nil
}

// deleteRoleInheritance 删除角色继承关系
func deleteRoleInheritance(ops app.CasbinInterf, c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)

	// 检查角色是否已继承自父角色
	if roleID == parentRoleID || parentRoleID == 0 {
		app.ZapLog.Warn("child role ID cannot be equal to parent role ID or parent role ID is 0")
		return nil
	}
	// 删除角色的继承关系
	return ops.DeleteRoleInheritance(roleID, parentRoleID, domain...)
}

// addRoleForUser 为用户分配角色
func addRoleForUser(ops app.CasbinInterf, c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)
	// 添加用户角色关系
	return ops.AddRolesForUserByID(userID, roles, domain...)
}

// editUserRoles 编辑用户的角色
func editUserRoles(ops app.CasbinInterf, c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)
	// 删除用户的所有角色
	if err := ops.DeleteRolesForUserByID(userID, nil, domain...); err != nil {
		return err
	}
	// 添加用户角色关系
	return ops.AddRolesForUserByID(userID, roles, domain...)
}

// deleteUserRoles 删除用户的角色关系
func deleteUserRoles(ops app.CasbinInterf, c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	domain := handleTenantID(c, tenantID...)
	// 删除用户角色关系
	return ops.DeleteRolesForUserByID(userID, roles, domain...)
}

// RunWithCasbin 将业务DB写与casbin策略写包进同一事务：fn 内用 tx 做库写、用 ops 做策略写
// （经 PermissionService.Use(ops) 调用），任一步失败整体回滚；
// 提交成功后刷新全局enforcer内存（失败仅告警，由定期自动重载兜底，数据已一致）
func (ps *PermissionService) RunWithCasbin(c context.Context, fn func(tx *gorm.DB, ops app.CasbinInterf) error) error {
	err := app.DB().WithContext(c).Transaction(func(tx *gorm.DB) error {
		ops, err := app.CasbinV2.NewTxCasbin(tx)
		if err != nil {
			return err
		}
		return fn(tx, ops)
	})
	if err != nil {
		return err
	}
	if err := app.CasbinV2.ReloadPolicy(); err != nil {
		app.ZapLog.Warn("事务提交后刷新全局casbin策略失败，等待自动重载", zap.Error(err))
	}
	return nil
}

// Use 返回绑定指定casbin操作目标的权限操作视图，用于RunWithCasbin事务闭包内调用，
// 使策略写入与业务表写在同一事务中提交/回滚
func (ps *PermissionService) Use(ops app.CasbinInterf) *ScopedPermissionService {
	return &ScopedPermissionService{ops: ops}
}

// ScopedPermissionService 事务内权限操作视图（目标为绑定事务的casbin enforcer）
type ScopedPermissionService struct {
	ops app.CasbinInterf
}

// DeleteRoleApis 删除角色的所有权限
func (s *ScopedPermissionService) DeleteRoleApis(c context.Context, roleID uint, tenantID ...uint) error {
	return deleteRoleApis(s.ops, c, roleID, tenantID...)
}

// AddPoliciesForRole 为角色分配资源权限，原有权限会被清除
func (s *ScopedPermissionService) AddPoliciesForRole(c context.Context, roleID uint, sysapilist models.SysApiList, tenantID ...uint) error {
	return addPoliciesForRole(s.ops, c, roleID, sysapilist, tenantID...)
}

// RebuildRolePoliciesInTx 在 RunWithCasbin 事务闭包内按「角色勾选菜单→菜单接口绑定」全量重建
// 单个角色的 casbin p 规则（供菜单删除等业务链路在删除数据后回收策略；tx 为同一事务的库句柄，
// 保证角色菜单读取看到的是本事务删除后的状态）。返回该角色重建后的接口数。
func (s *ScopedPermissionService) RebuildRolePoliciesInTx(tx *gorm.DB, c context.Context, roleID uint) (int, error) {
	return rebuildRolePoliciesInTx(c, tx, s.ops, roleID)
}

// AddRoleInheritance 添加角色继承关系
func (s *ScopedPermissionService) AddRoleInheritance(c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	return addRoleInheritance(s.ops, c, roleID, parentRoleID, tenantID...)
}

// EditRoleInheritance 编辑角色继承关系
func (s *ScopedPermissionService) EditRoleInheritance(c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	return editRoleInheritance(s.ops, c, roleID, parentRoleID, tenantID...)
}

// DeleteRoleInheritance 删除角色继承关系
func (s *ScopedPermissionService) DeleteRoleInheritance(c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	return deleteRoleInheritance(s.ops, c, roleID, parentRoleID, tenantID...)
}

// AddRoleForUser 为用户分配角色
func (s *ScopedPermissionService) AddRoleForUser(c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	return addRoleForUser(s.ops, c, userID, roles, tenantID...)
}

// EditUserRoles 编辑用户的角色
func (s *ScopedPermissionService) EditUserRoles(c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	return editUserRoles(s.ops, c, userID, roles, tenantID...)
}

// DeleteUserRoles 删除用户的角色关系
func (s *ScopedPermissionService) DeleteUserRoles(c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	return deleteUserRoles(s.ops, c, userID, roles, tenantID...)
}

// GetDomain 获取当前租户的Casbin域
func (ps *PermissionService) GetDomain(c context.Context) []string {
	return getDomain(c)
}

// PrefixDomain 为租户ID添加域前缀
func (ps *PermissionService) PrefixDomain(tenantID uint) string {
	return app.CasbinV2.PrefixDomain(tenantID)
}

// HandleTenantID 处理租户ID，若未指定则使用当前登录用户所处的租户的ID，返回nil时代表全局租户
func (ps *PermissionService) HandleTenantID(c context.Context, tenantID ...uint) []string {
	return handleTenantID(c, tenantID...)
}

// DeleteRoleApis 删除角色的所有权限
func (ps *PermissionService) DeleteRoleApis(c context.Context, roleID uint, tenantID ...uint) error {
	return deleteRoleApis(app.CasbinV2, c, roleID, tenantID...)
}

// AddPoliciesForRole 为角色分配资源权限，原有权限会被清除
func (ps *PermissionService) AddPoliciesForRole(c context.Context, roleID uint, sysapilist models.SysApiList, tenantID ...uint) error {
	return addPoliciesForRole(app.CasbinV2, c, roleID, sysapilist, tenantID...)
}

// AddRoleInheritance 添加角色继承关系
func (ps *PermissionService) AddRoleInheritance(c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	return addRoleInheritance(app.CasbinV2, c, roleID, parentRoleID, tenantID...)
}

// EditRoleInheritance 编辑角色继承关系
func (ps *PermissionService) EditRoleInheritance(c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	return editRoleInheritance(app.CasbinV2, c, roleID, parentRoleID, tenantID...)
}

// DeleteRoleInheritance 删除角色继承关系
func (ps *PermissionService) DeleteRoleInheritance(c context.Context, roleID uint, parentRoleID uint, tenantID ...uint) error {
	return deleteRoleInheritance(app.CasbinV2, c, roleID, parentRoleID, tenantID...)
}

// AddRoleForUser 为用户分配角色
func (ps *PermissionService) AddRoleForUser(c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	return addRoleForUser(app.CasbinV2, c, userID, roles, tenantID...)
}

// EditUserRoles 编辑用户的角色
func (ps *PermissionService) EditUserRoles(c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	return editUserRoles(app.CasbinV2, c, userID, roles, tenantID...)
}

// DeleteUserRoles 删除用户的角色关系
func (ps *PermissionService) DeleteUserRoles(c context.Context, userID uint, roles []uint, tenantID ...uint) error {
	return deleteUserRoles(app.CasbinV2, c, userID, roles, tenantID...)
}

// buildRoleTenantMap 从角色列表构建 roleID → TenantID 映射，用于以角色自身租户作为 casbin 域
func buildRoleTenantMap(roles models.SysRoleList) map[uint]uint {
	m := make(map[uint]uint, len(roles))
	for _, role := range roles {
		m[role.ID] = role.TenantID
	}
	return m
}

// rebuildRolePoliciesInTx 在 RunWithCasbin 事务内按「角色勾选菜单→菜单接口绑定」全量重建单个角色的
// casbin p 规则(先删该角色全部旧规则再按期望集写入——终态等价"缺失的补上、多余的移除"，事务内原子、
// 提交后 ReloadPolicy 才对外可见)；casbin 域一律以角色自身记录的 TenantID 为准。
// 角色不存在(可能已删除)时告警跳过；角色无任何菜单时清空其全部 p 规则。
// 返回该角色重建后的接口数。UpdateRoleApiPermissionsByMenuID/ByApiID/RefreshAllRolePermissions
// 与菜单删除回收共用本助手，保证期望集口径唯一。
func rebuildRolePoliciesInTx(c context.Context, tx *gorm.DB, ops app.CasbinInterf, roleID uint) (int, error) {
	var role models.SysRole
	if err := tx.Where("id = ?", roleID).First(&role).Error; err != nil {
		return 0, err
	}
	if role.IsEmpty() {
		// 角色不存在（可能已删除），跳过其权限重写
		app.ZapLog.Warn("角色不存在，跳过其API权限重写", zap.Uint("roleId", roleID))
		return 0, nil
	}

	// 查找该角色关联的所有菜单（事务内读）
	var roleMenusForRole models.SysRoleMenuList
	if err := tx.Where("role_id = ?", roleID).Find(&roleMenusForRole).Error; err != nil {
		return 0, err
	}

	// 如果角色没有关联任何菜单，则清除该角色的所有API权限
	if roleMenusForRole.IsEmpty() {
		if err := deleteRoleApis(ops, c, roleID, role.TenantID); err != nil {
			return 0, err
		}
		return 0, nil
	}

	// 提取菜单ID列表
	menuIDs := make([]uint, len(roleMenusForRole))
	for i, rm := range roleMenusForRole {
		menuIDs[i] = rm.MenuID
	}

	// 查找这些菜单关联的所有API（事务内读）
	var menus models.SysMenuList
	if err := tx.Preload("Apis").Where("id IN ?", menuIDs).Find(&menus).Error; err != nil {
		return 0, err
	}

	// 收集所有API（去重）
	var allApis models.SysApiList
	for _, menu := range menus {
		allApis = append(allApis, menu.Apis...)
	}
	allApis = allApis.Unique()

	// 为角色分配所有关联菜单的API权限（域以角色自身租户为准）
	if err := addPoliciesForRole(ops, c, roleID, allApis, role.TenantID); err != nil {
		return 0, err
	}
	return len(allApis), nil
}

// RolePermissionSummary 刷新用户权限的单角色汇总
type RolePermissionSummary struct {
	RoleID   uint   `json:"roleId"`
	RoleName string `json:"roleName"`
	ApiCount int    `json:"apiCount"` // 该角色重建后的接口权限数
}

// RefreshPermissionsResult 「刷新用户权限」按钮结果汇总
type RefreshPermissionsResult struct {
	Roles          []RolePermissionSummary `json:"roles"`          // 逐角色 p 规则汇总
	PolicyCount    int                     `json:"policyCount"`    // 重建后的 p 规则总数
	BindingAdded   int                     `json:"bindingAdded"`   // 按sys_user_role补建的用户-角色 g 规则条数
	BindingRemoved int                     `json:"bindingRemoved"` // 清理的失效用户-角色 g 规则条数
}

// RefreshAllRolePermissions 全量刷新 casbin 权限（菜单管理页「刷新用户权限」按钮后端），同一事务内两步：
// ①遍历 sys_role 全部角色，按当前「角色勾选菜单→菜单接口绑定」重建每个角色的 p 规则，用于修复
// 手工 SQL 注册接口（只落 sys_api/sys_menu_api 未触发策略重算）、历史脏数据等场景的策略漂移；
// 与角色授权保存(SetMenuApis/AddRoleMenu)同一套期望集口径。
// ②按 sys_user_role 全量同步用户-角色 g 规则（见 syncUserGroupingRulesInTx），修复手工 SQL 建号
// 只写 sys_user_role 未写 casbin 等场景的用户-角色绑定漂移（如手工建的商家号登录 getRouters 全拒）。
// 任一步失败整体回滚，提交成功后统一刷新 enforcer。
func (ps *PermissionService) RefreshAllRolePermissions(c context.Context) (RefreshPermissionsResult, error) {
	// 全部角色（含各租户；casbin 域以角色自身 TenantID 为准）
	var allRoles models.SysRoleList
	if err := allRoles.Find(c, func(db *gorm.DB) *gorm.DB {
		return db.Order("id")
	}); err != nil {
		return RefreshPermissionsResult{}, err
	}

	result := RefreshPermissionsResult{}
	// 事务内逐角色重算API权限并重写casbin策略（任一角色失败整体回滚，提交后统一刷新enforcer）
	err := ps.RunWithCasbin(c, func(tx *gorm.DB, ops app.CasbinInterf) error {
		result.Roles = make([]RolePermissionSummary, 0, len(allRoles))
		result.PolicyCount = 0
		for _, role := range allRoles {
			count, rerr := rebuildRolePoliciesInTx(c, tx, ops, role.ID)
			if rerr != nil {
				return rerr
			}
			result.Roles = append(result.Roles, RolePermissionSummary{RoleID: role.ID, RoleName: role.Name, ApiCount: count})
			result.PolicyCount += count
		}

		// p 规则重建后，同一事务内按 sys_user_role 全量同步用户-角色 g 规则
		added, removed, serr := syncUserGroupingRulesInTx(tx, ops)
		if serr != nil {
			return serr
		}
		result.BindingAdded = added
		result.BindingRemoved = removed
		return nil
	})
	if err != nil {
		return RefreshPermissionsResult{}, err
	}
	return result, nil
}

// userBindingKey 用户-角色绑定在期望集/实际集中的唯一键（domain 为已加前缀的域串，"*"=全局域）
type userBindingKey struct {
	userID uint
	roleID uint
	domain string
}

// syncUserGroupingRulesInTx 在 RunWithCasbin 事务闭包内按 sys_user_role 全量同步用户-角色 casbin g 规则。
// 数据流：tx 读 sys_user_role 全量行组装期望集（内存，见 buildUserBindingExpectedSet）→ ops 读事务
// enforcer 的实际 g 规则（事务快照）→ 差集按（用户,域）分组：先清失效、后补缺失，均经既有接口方法
// 落 sys_casbin_rule（与业务写同事务）。只碰 v0=user_ 前缀的行，role→role 继承行与 malformed 行不碰。
// 返回补建/清理的 g 规则条数。
func syncUserGroupingRulesInTx(tx *gorm.DB, ops app.CasbinInterf) (added, removed int, err error) {
	expected, err := buildUserBindingExpectedSet(tx, ops)
	if err != nil {
		return 0, 0, err
	}

	// 实际集：事务 enforcer 内存中的全部 g 规则（[v0,v1,v2]），仅保留 user→role 形态的行
	grouping, gerr := ops.GetEnforcer().GetGroupingPolicy()
	if gerr != nil {
		return 0, 0, gerr
	}
	actual := make([]userBindingKey, 0, len(grouping))
	for _, rule := range grouping {
		if binding, ok := parseUserBindingRule(rule); ok {
			actual = append(actual, binding)
		}
	}

	toAdd, toRemove := diffUserGroupingRules(expected, actual)

	// 按（用户,域）聚合后先清失效再补缺失（两组间无依赖，组内批量走既有接口）
	removeGroups := groupUserBindings(toRemove)
	for key, roleIDs := range removeGroups {
		if err = ops.DeleteRolesForUserByID(key.userID, roleIDs, domainArgs(key.domain)...); err != nil {
			return 0, 0, err
		}
		removed += len(roleIDs)
	}
	addGroups := groupUserBindings(toAdd)
	for key, roleIDs := range addGroups {
		if err = ops.AddRolesForUserByID(key.userID, roleIDs, domainArgs(key.domain)...); err != nil {
			return 0, 0, err
		}
		added += len(roleIDs)
	}
	if added > 0 || removed > 0 {
		app.ZapLog.Info("按sys_user_role同步用户-角色g规则完成",
			zap.Int("added", added), zap.Int("removed", removed))
	}
	return added, removed, nil
}

// buildUserBindingExpectedSet 事务内读 sys_user_role 全量行，结合在册用户/角色组装期望绑定集（内存组装）。
// sys_user_role 是用户-角色绑定的全量权威源（所有 casbin g 写点都同步维护该表）；
// 孤行（用户或角色已软删）跳过。casbin 域以角色自身 TenantID 为准（与 p 规则域口径一致）：
// TenantID>0 → domain_<id>，=0 → 全局"*"（sys_users.tenant_id 全代码无写点恒 0，不可作域依据）。
func buildUserBindingExpectedSet(tx *gorm.DB, ops app.CasbinInterf) (map[userBindingKey]struct{}, error) {
	var userRoles models.SysUserRoleList
	if err := tx.Find(&userRoles).Error; err != nil {
		return nil, err
	}
	if len(userRoles) == 0 {
		return map[userBindingKey]struct{}{}, nil
	}

	// 收集用户/角色ID（内存去重）后批量读在册行（软删行被 gorm 自动过滤）
	userIDSet := make(map[uint]struct{}, len(userRoles))
	roleIDSet := make(map[uint]struct{}, len(userRoles))
	for _, ur := range userRoles {
		userIDSet[ur.UserID] = struct{}{}
		roleIDSet[ur.RoleID] = struct{}{}
	}
	userIDs := make([]uint, 0, len(userIDSet))
	for id := range userIDSet {
		userIDs = append(userIDs, id)
	}
	roleIDs := make([]uint, 0, len(roleIDSet))
	for id := range roleIDSet {
		roleIDs = append(roleIDs, id)
	}

	var users models.UserList
	if err := tx.Where("id IN ?", userIDs).Find(&users).Error; err != nil {
		return nil, err
	}
	aliveUsers := make(map[uint]struct{}, len(users))
	for _, u := range users {
		aliveUsers[u.ID] = struct{}{}
	}

	var roles models.SysRoleList
	if err := tx.Where("id IN ?", roleIDs).Find(&roles).Error; err != nil {
		return nil, err
	}
	roleDomains := make(map[uint]string, len(roles))
	for _, r := range roles {
		roleDomains[r.ID] = bindingDomain(ops, r.TenantID)
	}

	expected := make(map[userBindingKey]struct{}, len(userRoles))
	for _, ur := range userRoles {
		if _, ok := aliveUsers[ur.UserID]; !ok {
			continue
		}
		domain, ok := roleDomains[ur.RoleID]
		if !ok {
			continue
		}
		expected[userBindingKey{userID: ur.UserID, roleID: ur.RoleID, domain: domain}] = struct{}{}
	}
	return expected, nil
}

// bindingDomain 用户-角色绑定的 casbin 域串：租户>0 → domain_<id>，否则全局"*"
func bindingDomain(ops app.CasbinInterf, roleTenantID uint) string {
	if roleTenantID > 0 {
		return ops.PrefixDomain(roleTenantID)
	}
	return "*"
}

// parseUserBindingRule 解析一条 g 规则（[v0,v1,v2]）为用户-角色绑定；仅接受
// v0=user_<id> 且 v1=role_<id> 的行（role→role 继承行与 malformed 行返回 ok=false）
func parseUserBindingRule(rule []string) (userBindingKey, bool) {
	if len(rule) < 3 ||
		!strings.HasPrefix(rule[0], casbinhelper.UserPrefix) ||
		!strings.HasPrefix(rule[1], casbinhelper.RolePrefix) {
		return userBindingKey{}, false
	}
	userID, uerr := strconv.Atoi(strings.TrimPrefix(rule[0], casbinhelper.UserPrefix))
	if uerr != nil || userID <= 0 {
		return userBindingKey{}, false
	}
	roleID, rerr := strconv.Atoi(strings.TrimPrefix(rule[1], casbinhelper.RolePrefix))
	if rerr != nil || roleID <= 0 {
		return userBindingKey{}, false
	}
	return userBindingKey{userID: uint(userID), roleID: uint(roleID), domain: rule[2]}, true
}

// diffUserGroupingRules 纯函数：期望集与实际集比对，返回需补建（expected−actual）
// 与需清理（actual−expected）的绑定
func diffUserGroupingRules(expected map[userBindingKey]struct{}, actual []userBindingKey) (toAdd, toRemove []userBindingKey) {
	actualSet := make(map[userBindingKey]struct{}, len(actual))
	for _, b := range actual {
		actualSet[b] = struct{}{}
	}
	toAdd = make([]userBindingKey, 0, len(expected))
	for b := range expected {
		if _, ok := actualSet[b]; !ok {
			toAdd = append(toAdd, b)
		}
	}
	toRemove = make([]userBindingKey, 0, len(actual))
	for _, b := range actual {
		if _, ok := expected[b]; !ok {
			toRemove = append(toRemove, b)
		}
	}
	return toAdd, toRemove
}

// groupUserBindings 按（用户,域）聚合绑定列表，供按组调用 casbin 批量接口
func groupUserBindings(bindings []userBindingKey) map[userBindingKey][]uint {
	groups := make(map[userBindingKey][]uint, len(bindings))
	for _, b := range bindings {
		key := userBindingKey{userID: b.userID, domain: b.domain}
		groups[key] = append(groups[key], b.roleID)
	}
	return groups
}

// domainArgs casbin 域参数转换：全局域"*"传空 variadic（由 HandlerDomain 兜底为"*"），租户域原样传递
func domainArgs(domain string) []string {
	if domain == "*" {
		return nil
	}
	return []string{domain}
}

// UpdateRoleApiPermissionsByMenuID 根据菜单ID调整与该菜单关联的角色的API权限
// casbin 域一律以各角色自身记录的 TenantID 为准，整个"读角色菜单/API + 策略重写"在事务内完成
func (ps *PermissionService) UpdateRoleApiPermissionsByMenuID(c context.Context, menuID uint) (err error) {
	// 1. 查找与指定菜单ID关联的所有角色
	var roleMenus models.SysRoleMenuList
	if err = roleMenus.Find(c, func(db *gorm.DB) *gorm.DB {
		return db.Where("menu_id = ?", menuID).Preload("Role")
	}); err != nil {
		return
	}

	// 如果没有关联的角色，直接返回
	if roleMenus.IsEmpty() {
		return
	}

	// 获取关联角色
	roles := roleMenus.GetRoles()

	// 2. 事务内为每个关联角色重算API权限并重写casbin策略（任一角色失败整体回滚；
	//    逐角色重算逻辑见 rebuildRolePoliciesInTx，与刷新用户权限/菜单删除回收共用）
	return ps.RunWithCasbin(c, func(tx *gorm.DB, ops app.CasbinInterf) error {
		for _, role := range roles {
			if _, err := rebuildRolePoliciesInTx(c, tx, ops, role.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateRoleApiPermissionsByApiID 根据API ID调整与该API关联的角色的权限
// casbin 域一律以各角色自身记录的 TenantID 为准（修复跨租户角色的策略被写入调用方租户域），
// 整个"读角色菜单/API + 策略重写"在事务内完成
func (ps *PermissionService) UpdateRoleApiPermissionsByApiID(c context.Context, apiID uint) (err error) {
	// 1. 通过api_id查找关联的menu_id
	var menuIds []uint
	err = app.DB().WithContext(c).Model(&models.SysMenuApi{}).Where("api_id = ?", apiID).Pluck("menu_id", &menuIds).Error
	if err != nil {
		return
	}

	// 如果没有关联的菜单，直接返回
	if len(menuIds) == 0 {
		return
	}

	// 2. 通过menu_id查找关联的role_id
	var roleMenus models.SysRoleMenuList
	if err = roleMenus.Find(c, func(db *gorm.DB) *gorm.DB {
		return db.Where("menu_id IN ?", menuIds)
	}); err != nil {
		return
	}

	// 如果没有关联的角色，直接返回
	if roleMenus.IsEmpty() {
		return
	}

	// 提取关联角色ID列表（去重）
	roleIDSet := make(map[uint]bool)
	for _, rm := range roleMenus {
		roleIDSet[rm.RoleID] = true
	}

	// 3. 事务内为每个关联角色重算API权限并重写casbin策略（任一角色失败整体回滚；
	//    逐角色重算逻辑见 rebuildRolePoliciesInTx，与刷新用户权限/菜单删除回收共用）
	return ps.RunWithCasbin(c, func(tx *gorm.DB, ops app.CasbinInterf) error {
		for roleID := range roleIDSet {
			if _, err := rebuildRolePoliciesInTx(c, tx, ops, roleID); err != nil {
				return err
			}
		}
		return nil
	})
}
