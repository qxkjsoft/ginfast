-- 刷新用户权限功能(2026-12-30,自主仓 ginfast 移植)配套注册:菜单管理页新按钮,
-- 点击后全量重建所有角色的 casbin API 权限(缺失的补上、多余的移除)
-- 目标库:gin-fast-tenant-demosite;ID 显式分配(写本文件时在线库 max_api=535, max_menu=140598,
-- max_casbin_rule=961;重跑前需先查 MAX(id) 重新分配)
-- 租户版角色口径:role_1=系统管理员、role_2=演示(两角色现均持有 setApis/分配权限,故引导双绑定)
START TRANSACTION;

-- 1. 接口 sys_api((path,method) 唯一)
INSERT INTO sys_api (id, title, path, method, api_group, created_at, updated_at, deleted_at, created_by) VALUES
  (536, '刷新用户权限', '/api/sysMenu/refreshPermissions', 'POST', '菜单管理', NOW(), NOW(), NULL, 1);

-- 2. 按钮菜单(镜像 140414「分配权限」按钮结构,挂菜单管理页 140412 下)
INSERT INTO sys_menu (id, parent_id, path, name, redirect, component, title, is_full, hide, disable, keep_alive, affix, link, iframe, svg_icon, icon, sort, type, is_link, permission, created_at, updated_at, deleted_at, created_by) VALUES
  (140599, 140412, '', '', '', '', '刷新用户权限', 0, 0, 0, 1, 0, '', 0, '', '', 0, 3, 0, 'system:menu:refreshPermissions', NOW(), NOW(), NULL, 1);

-- 3. 角色-菜单关联(role_1/role_2,镜像「分配权限」按钮的既有绑定;
--    没有本行,首次「刷新」会把第 5 步的引导策略当多余规则删除,导致按钮自锁)
INSERT INTO sys_role_menu (role_id, menu_id) VALUES (1, 140599), (2, 140599);

-- 4. 菜单-接口关联 sys_menu_api
INSERT INTO sys_menu_api (menu_id, api_id) VALUES (140599, 536);

-- 5. casbin 引导策略(自举:本按钮自身需要权限才能被点击;其余角色/接口的权限由按钮功能本身重建)
INSERT INTO sys_casbin_rule (ptype, v0, v1, v2, v3) VALUES
  ('p', 'role_1', '/api/sysMenu/refreshPermissions', 'POST', '*'),
  ('p', 'role_2', '/api/sysMenu/refreshPermissions', 'POST', '*');

COMMIT;
