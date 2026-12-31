package datascope

import (
	"errors"
	"gin-fast/app/global/app"
	"gin-fast/app/models"
	"gin-fast/app/utils/common"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 获取用户及其在指定租户下的角色；userTenantID 为用户默认归属租户（0=全局用户，不按租户过滤）
func getUserRoles(userID, tenantID uint) (userTenantID uint, roles []*models.SysRole, err error) {
	var user models.User
	err = app.DB().Preload("Roles").Where("id = ?", userID).First(&user).Error
	if err != nil {
		return
	}
	userTenantID, roles = user.TenantID, user.Roles
	// 租户用户只保留当前登录租户下的角色，防止其他租户的角色（如"全部数据"）放大本租户数据权限
	if userTenantID != 0 {
		filtered := roles[:0]
		for _, role := range roles {
			if role.TenantID == tenantID {
				filtered = append(filtered, role)
			}
		}
		roles = filtered
	}
	return
}

// 获取部门及其所有子部门ID
func getDepartmentAndChildrenIDs(departmentTree models.SysDepartmentList, deptID uint) ([]uint, error) {

	if departmentTree.IsEmpty() {
		return []uint{deptID}, nil
	}
	// 递归查找目标部门（支持任意层级）
	var findDepartment func(depts models.SysDepartmentList, targetID uint) *models.SysDepartment
	findDepartment = func(depts models.SysDepartmentList, targetID uint) *models.SysDepartment {
		for _, dept := range depts {
			if dept.ID == targetID {
				return dept
			}
			if len(dept.Children) > 0 {
				if found := findDepartment(dept.Children, targetID); found != nil {
					return found
				}
			}
		}
		return nil
	}

	// 查找目标部门
	targetDept := findDepartment(departmentTree, deptID)

	if targetDept == nil {
		return []uint{deptID}, nil
	}

	// 递归获取所有子部门ID
	var getAllChildrenIDs func(dept *models.SysDepartment, ids *[]uint)
	getAllChildrenIDs = func(dept *models.SysDepartment, ids *[]uint) {
		*ids = append(*ids, dept.ID)
		if len(dept.Children) > 0 {
			for _, child := range dept.Children {
				getAllChildrenIDs(child, ids)
			}
		}
	}

	var deptIDs []uint
	getAllChildrenIDs(targetDept, &deptIDs)
	return deptIDs, nil
}

// 字符串转uint切片
func stringToUintSlice(s string) ([]uint, error) {
	if s == "" {
		return []uint{}, nil
	}

	parts := strings.Split(s, ",")
	var result []uint
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			id, err := strconv.ParseUint(part, 10, 32)
			if err != nil {
				return nil, err
			}
			result = append(result, uint(id))
		}
	}
	return result, nil
}

// 获取用户所属部门ID
func getUserDepartmentID(userID uint) (uint, error) {
	var user models.User
	err := app.DB().Select("dept_id").Where("id = ?", userID).First(&user).Error
	if err != nil {
		return 0, err
	}
	return user.DeptID, nil
}

// 根据部门ID获取用户ID列表
func getUserIDsByDepartmentIDs(deptIDs []uint) ([]uint, error) {
	if len(deptIDs) == 0 {
		return []uint{}, nil
	}

	var users []models.User
	err := app.DB().Select("id").Where("dept_id IN ?", deptIDs).Find(&users).Error
	if err != nil {
		return nil, err
	}

	var userIDs []uint
	for _, user := range users {
		userIDs = append(userIDs, user.ID)
	}
	return userIDs, nil
}

// ResolveDataScope 解析当前登录用户的数据权限:可见用户集与是否不限。
// 返回值约定:
//   - unrestricted=true: 不加任何过滤(超管旁路,或任一角色 data_scope=1 全部数据)
//   - unrestricted=false: userIDs=可见用户ID集(含当前用户自己;无角色/角色或部门查询失败兜底为仅本人)
//   - err: 请求身份无效(claims 缺失或用户ID为0),调用方按空集处理
//
// data_scope 语义: 0/无角色=仅本人(兜底) 1=全部 2=自定义(sys_role.checked_depts)
// 3=本部门(sys_users.dept_id) 4=本部门及以下(sys_department 递归树);多角色取用户集并集。
// 数据流: 每次调用实时查库 sys_users→sys_user_role→sys_role→sys_department→sys_users(不缓存)。
func ResolveDataScope(c *gin.Context) (userIDs []uint, unrestricted bool, err error) {
	claims := common.GetClaims(c)
	if claims == nil {
		return nil, false, errors.New("无有效登录身份")
	}

	userID := claims.UserID
	if userID == 0 {
		return nil, false, errors.New("无有效登录用户")
	}
	// 不检查权限的用户（含 initadmin 超管初始化用户）直接返回所有数据
	if common.IsSkipAuthUser(userID) {
		return nil, true, nil
	}

	// 获取用户角色（租户用户只取当前登录租户下的角色）
	userTenantID, roles, roleErr := getUserRoles(userID, claims.TenantID)
	if roleErr != nil || len(roles) == 0 {
		// 没有角色或查询失败，默认只能查看自己的数据
		return []uint{userID}, false, nil
	}

	// 任一角色为全部数据即有全表权限，不添加任何限制
	for _, role := range roles {
		if role.DataScope == 1 {
			return nil, true, nil
		}
	}

	// 获取用户所属部门ID（只查询一次）
	userDeptID, _ := getUserDepartmentID(userID)

	// 构建部门树（租户用户只加载当前登录租户的部门，防止跨租户部门混入）
	var allDepartments models.SysDepartmentList
	deptQuery := app.DB()
	if userTenantID != 0 {
		deptQuery = deptQuery.Where("tenant_id = ?", claims.TenantID)
	}
	if err := deptQuery.Find(&allDepartments).Error; err != nil {
		// 查询失败，默认只能查看自己的数据
		return []uint{userID}, false, nil
	}
	// 构建部门树
	departmentTree := allDepartments.BuildTree()

	// 收集所有需要处理的部门ID（多角色取并集）
	var allDeptIDs []uint
	for _, role := range roles {
		switch role.DataScope {
		case 2: // 查询checked_depts字段定义的部门所属用户创建的数据
			if role.CheckedDepts != "" {
				deptIDs, err := stringToUintSlice(role.CheckedDepts)
				if err == nil && len(deptIDs) > 0 {
					allDeptIDs = append(allDeptIDs, deptIDs...)
				}
			}

		case 3: // 查询自身所属部门的所属用户创建的数据
			if userDeptID != 0 {
				allDeptIDs = append(allDeptIDs, userDeptID)
			}

		case 4: // 查询自身所属部门及该部门下所有子级部门的所属用户创建的数据
			if userDeptID != 0 {
				deptIDs, err := getDepartmentAndChildrenIDs(departmentTree, userDeptID)
				if err == nil && len(deptIDs) > 0 {
					allDeptIDs = append(allDeptIDs, deptIDs...)
				}
			}
		}
	}

	// 租户用户：过滤掉不属于当前租户的部门（如 CheckedDepts 配置了其他租户的部门ID）
	if userTenantID != 0 {
		deptSet := make(map[uint]bool, len(allDepartments))
		for _, dept := range allDepartments {
			deptSet[dept.ID] = true
		}
		filteredIDs := allDeptIDs[:0]
		for _, deptID := range allDeptIDs {
			if deptSet[deptID] {
				filteredIDs = append(filteredIDs, deptID)
			}
		}
		allDeptIDs = filteredIDs
	}

	// 去重部门ID
	allowedDeptIDs := make(map[uint]bool)
	for _, deptID := range allDeptIDs {
		allowedDeptIDs[deptID] = true
	}

	// 将部门ID转换为切片
	var deptIDSlice []uint
	for deptID := range allowedDeptIDs {
		deptIDSlice = append(deptIDSlice, deptID)
	}

	// 批量查询所有相关部门的用户ID
	var allowedUserIDs []uint
	if len(deptIDSlice) > 0 {
		deptUserIDs, err := getUserIDsByDepartmentIDs(deptIDSlice)
		if err == nil {
			allowedUserIDs = append(allowedUserIDs, deptUserIDs...)
		}
	}

	// 添加当前用户ID（默认可以查看自己的数据）
	allowedUserIDs = append(allowedUserIDs, userID)

	// 去重用户ID
	userIDMap := make(map[uint]bool)
	for _, uid := range allowedUserIDs {
		if !userIDMap[uid] {
			userIDMap[uid] = true
			userIDs = append(userIDs, uid)
		}
	}

	return userIDs, false, nil
}

// 数据权限过滤(默认可以查看自己创建的数据,过滤列=created_by)
func GetDataScope(c *gin.Context) func(db *gorm.DB) *gorm.DB {
	return getDataScopeOnColumn(c, "created_by")
}

// GetDataScopeOn 数据权限过滤,过滤列由调用方指定(业务表归属列,如 user_id)。
// column 只允许传代码内字面量,不拼接请求输入。
// 以 gorm Scopes(func) 形式追加:计数(GetTotal)与列表(Find)须传同一 scope 保证口径一致。
func GetDataScopeOn(c *gin.Context, column string) func(db *gorm.DB) *gorm.DB {
	return getDataScopeOnColumn(c, column)
}

// getDataScopeOnColumn 数据权限 scope 通用实现:身份无效=空集,超管/全部数据=不过滤,其余=列 IN (可见用户集)
func getDataScopeOnColumn(c *gin.Context, column string) func(db *gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		userIDs, unrestricted, err := ResolveDataScope(c)
		if err != nil {
			return db.Where("1 = 0")
		}
		if unrestricted {
			return db
		}
		return db.Where(column+" IN ?", userIDs)
	}
}
