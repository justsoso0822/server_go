package dao

import (
	"context"
	"errors"
	"fmt"
	"time"

	"app/dao/model"
	"app/tools/autodb"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func GetUserBag(ctx context.Context, uid int64, chapter int) ([]model.UserBag, error) {
	db, err := db(ctx)
	if err != nil {
		return nil, err
	}
	var rows []model.UserBag
	err = db.Where("uid = ? AND chapter = ?", uid, chapter).Find(&rows).Error
	return rows, err
}

func GetUserBagTp(ctx context.Context, uid int64, chapter int) ([]model.UserBagTp, error) {
	db, err := db(ctx)
	if err != nil {
		return nil, err
	}
	var rows []model.UserBagTp
	err = db.Where("uid = ? AND chapter = ?", uid, chapter).Find(&rows).Error
	return rows, err
}

func GetUserTask(ctx context.Context, uid int64, minID, maxID int) (*model.UserTask, error) {
	db, err := db(ctx)
	if err != nil {
		return nil, err
	}
	var row model.UserTask
	err = db.
		Where("uid = ? AND taskid >= ? AND taskid <= ?", uid, minID, maxID).
		Limit(1).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

func InsertUserTask(ctx context.Context, t *model.UserTask) error {
	db, err := db(ctx)
	if err != nil {
		return err
	}
	return db.Create(t).Error
}

func DeleteDoneUserTasks(ctx context.Context, uid int64, minID, maxID int) error {
	db, err := db(ctx)
	if err != nil {
		return err
	}
	return db.
		Where("uid = ? AND taskid >= ? AND taskid <= ? AND done = ?", uid, minID, maxID, 1).
		Delete(&model.UserTask{}).Error
}

// UpsertUserOnlineTime 以 (uid, day) 主键做 upsert：
// 记录不存在时插入 tm_online=delta、tm_update=tmUpdate；
// 已存在时 tm_online 累加 delta 并刷新 tm_update。
// MySQL 下生成 ON DUPLICATE KEY UPDATE，单条语句原子执行，避免先 UPDATE 再 INSERT 的并发竞态。
// 累加必须用 gorm.Expr，不能 UpdateAll——后者会把 tm_online 覆盖成 delta。
// Create 时带上 TmUpdate，避免 time.Time 零值写入 datetime 列。
func UpsertUserOnlineTime(ctx context.Context, uid int64, day time.Time, delta int32, tmUpdate time.Time) error {
	db, err := db(ctx)
	if err != nil {
		return err
	}
	return db.Clauses(clause.OnConflict{
		DoUpdates: clause.Assignments(map[string]any{
			// tm_online 允许 NULL，NULL + n 仍为 NULL，需要 IFNULL 兜底。
			"tm_online": gorm.Expr("IFNULL(tm_online, 0) + ?", delta),
			"tm_update": tmUpdate,
		}),
	}).Create(&model.UserOnline{
		UID: uid, Day: day, TmOnline: delta, TmUpdate: tmUpdate,
	}).Error
}

func GetPrfTaskMinMax(ctx context.Context, ser int) (minID, maxID int, err error) {
	type prfTaskMinMax struct {
		Min int
		Max int
	}
	res, err := autodb.Cache(ctx, fmt.Sprintf("prf_task_min_max:%d", ser), time.Minute, func() (prfTaskMinMax, error) {
		db, err := db(ctx)
		if err != nil {
			return prfTaskMinMax{}, err
		}
		var r prfTaskMinMax
		err = db.Model(&model.PrfTask{}).
			Select("COALESCE(MIN(id), 0) AS min, COALESCE(MAX(id), 0) AS max").
			Where("ser = ?", ser).
			Scan(&r).Error
		return r, err
	})
	return res.Min, res.Max, err
}

func GetPrfTaskByID(ctx context.Context, id int) (*model.PrfTask, error) {
	db, err := db(ctx)
	if err != nil {
		return nil, err
	}
	var row model.PrfTask
	err = db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

func GetNextPrfTask(ctx context.Context, ser, afterID int) (int, error) {
	db, err := db(ctx)
	if err != nil {
		return 0, err
	}
	var row model.PrfTask
	err = db.Select("id").
		Where("ser = ? AND id > ?", ser, afterID).
		Order("id").Limit(1).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return int(row.ID), nil
}

func GetLoopStartPrfTask(ctx context.Context, ser int) (int, error) {
	db, err := db(ctx)
	if err != nil {
		return 0, err
	}
	var row model.PrfTask
	err = db.Select("id").
		Where("ser = ? AND start_loop = ?", ser, 1).
		Order("id").Limit(1).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return int(row.ID), nil
}
