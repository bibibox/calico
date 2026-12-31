package calico

import (
	"database/sql"
	"fmt"
	"log"
	"os"
)

// dbSchemaVersion is herd.db's PRAGMA user_version. Raise it with every change to what openDB sets up (a test tells):
//   - by one for what an older Calico can do without, a column with a default, a table, an index. update.sh going back
//     to the last build must find a database it can go on with;
//   - to the next thousand for what it would misread or damage. It then refuses the database.
//
// 0 is any database from before there was a version.
const dbSchemaVersion = 1000

// checkDBVersion comes before openDB changes anything, if only the journal mode: what is in a database this Calico
// cannot use stays as it is. It opens the file for writing all the same, for SQLite to put away the log of a Hub that
// was killed: left there, it would be played over the backup restored in its place.
func checkDBVersion(path string) (version int, err error) {
	if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
		return 0, nil // yet to be made
	}
	db, err := openGuardedSQLiteDB(fmt.Sprintf("file:%s?mode=rw&_pragma=busy_timeout(%d)", path, sqliteBusyTimeoutMS))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return 0, err
	}
	if version/1000 > dbSchemaVersion/1000 {
		return version, fmt.Errorf("数据库已被更新版本的 Calico 升级（结构版本 %d，当前程序最高支持 %d），继续使用会损坏数据：请更新 Calico，或恢复升级前的备份",
			version, dbSchemaVersion/1000*1000+999)
	}
	if version > dbSchemaVersion {
		log.Printf("db: from a newer Calico (schema %d, this one has %d); what it added is left alone", version, dbSchemaVersion)
	}
	return version, nil
}

// markDBVersion records that a database of the given version has been brought up to this Calico's.
func markDBVersion(db *sql.DB, version int) error {
	if version >= dbSchemaVersion {
		return nil // a newer one's stays: what it added is still there
	}
	_, err := db.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, dbSchemaVersion))
	return err
}
