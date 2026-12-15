-- 存量库升级:sys_job_results 增加 detail 列(定时任务执行详情,任务标识+计数摘要)
-- 配套代码:app/utils/schedulerhelper(runid.go/RunDetail)、app/scheduler/result_handler.go、
--          app/models/sysjobresults.go(Detail/JobName)
-- 全新库直接执行 resource/database/ 下对应数据库的结构脚本即可,无需本文件。

-- MySQL
ALTER TABLE `sys_job_results`
  ADD COLUMN `detail` varchar(1000) COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT '' COMMENT '完成情况详情:定时任务标识+本轮成功/跳过/失败计数摘要(执行器写入)' AFTER `error`;

-- PostgreSQL(如使用)
-- ALTER TABLE sys_job_results ADD COLUMN detail VARCHAR(1000) NOT NULL DEFAULT '';
-- COMMENT ON COLUMN sys_job_results.detail IS '完成情况详情:定时任务标识+本轮成功/跳过/失败计数摘要(执行器写入)';

-- SQL Server(如使用)
-- ALTER TABLE [sys_job_results] ADD [detail] NVARCHAR(1000) NOT NULL DEFAULT '';
