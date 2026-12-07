package handler

import (
	"app/define"
	"app/middleware"
	"app/service"
	"app/tools/autodb"

	"github.com/gin-gonic/gin"
)

func ResVersion(c *gin.Context) {
	ctx := c.Request.Context()
	key := middleware.GetPathParamString(c, "key", "")
	if key == "" {
		fail(c, "参数错误1")
		return
	}
	out, err := service.GetResVersion(ctx, key)
	if err != nil {
		fail(c, err.Error())
		return
	}
	rawOK(c, out)
}

func TestIndex(c *gin.Context) {
	ctx := c.Request.Context()
	db, err := autodb.DB(ctx)
	if err != nil {
		fail(c, err.Error())
		return
	}
	var rows []define.Obj
	db.Raw(`SELECT u.uid, u.openid, log.time FROM user u
		LEFT JOIN log_login log ON u.uid = log.uid
		WHERE u.uid = ?
		ORDER BY log.time DESC`, 13081).Scan(&rows)
	ok(c, rows)
}

func TestDB(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	if uid == 0 {
		fail(c, errParam)
		return
	}
	db, err := autodb.DB(ctx)
	if err != nil {
		fail(c, err.Error())
		return
	}
	var row define.Obj
	db.Raw("SELECT * FROM user WHERE uid = ?", uid).Scan(&row)
	ok(c, row)
}
