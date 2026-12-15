package service

import (
	"gin-fast/app/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SysJobResultsService sys_job_results服务
type SysJobResultsService struct{}

// NewSysJobResultsService 创建sys_job_results服务
func NewSysJobResultsService() *SysJobResultsService {
	return &SysJobResultsService{}
}

// Delete 删除sys_job_results
func (s *SysJobResultsService) Delete(c *gin.Context, id uint64) error {
	// 查找sys_job_results记录
	sysJobResults := models.NewSysJobResults()
	if err := sysJobResults.GetByID(c, id); err != nil {
		return err
	}

	// 删除数据库记录
	if err := sysJobResults.Delete(c); err != nil {
		return err
	}

	return nil
}

// GetByID 根据ID获取sys_job_results
func (s *SysJobResultsService) GetByID(c *gin.Context, id uint64) (*models.SysJobResults, error) {
	// 查找sys_job_results记录
	sysJobResults := models.NewSysJobResults()
	if err := sysJobResults.GetByID(c, id); err != nil {
		return nil, err
	}

	return sysJobResults, nil
}

// List sys_job_results列表（分页查询）
func (s *SysJobResultsService) List(c *gin.Context, req models.SysJobResultsListRequest) (*models.SysJobResultsList, int64, error) {
	// 获取总数
	sysJobResultsList := models.NewSysJobResultsList()
	scopes := []func(*gorm.DB) *gorm.DB{req.Handle()}
	total, err := sysJobResultsList.GetTotal(c, scopes...)
	if err != nil {
		return nil, 0, err
	}
	// 默认按执行时间倒序,最新结果在前
	scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Order("id DESC") })
	scopes = append(scopes, req.Paginate())
	// 获取分页数据
	err = sysJobResultsList.Find(c, scopes...)
	if err != nil {
		return nil, 0, err
	}

	// 批量回填任务名称(仅内存组装,不落库):按本页结果收集 distinct job_id,
	// 一次 IN 查询 sys_jobs 取 name;任务已被软删的记录 JobName 留空
	jobIds := make([]string, 0, len(*sysJobResultsList))
	idSet := make(map[string]struct{}, len(*sysJobResultsList))
	for _, r := range *sysJobResultsList {
		if r.JobId == "" {
			continue
		}
		if _, ok := idSet[r.JobId]; ok {
			continue
		}
		idSet[r.JobId] = struct{}{}
		jobIds = append(jobIds, r.JobId)
	}
	if len(jobIds) > 0 {
		jobs := models.NewSysJobsList()
		if err := jobs.Find(c, func(d *gorm.DB) *gorm.DB { return d.Where("id IN ?", jobIds) }); err != nil {
			return nil, 0, err
		}
		nameMap := make(map[string]string, len(jobIds))
		for _, j := range *jobs {
			nameMap[j.Id] = j.Name
		}
		for i := range *sysJobResultsList {
			if name, ok := nameMap[(*sysJobResultsList)[i].JobId]; ok {
				(*sysJobResultsList)[i].JobName = name
			}
		}
	}

	return sysJobResultsList, total, nil
}
