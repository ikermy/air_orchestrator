package app

import (
	"context"
	"database/sql"

	"github.com/ikermy/air-common/v2/pkg/migrate"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// runAutoMigrate применяет встроенные миграции air-common к переданному
// соединению. Вызывается только при config.DBAutoMigrate().
//
// Если таблицы schema_migrations нет, база считается неверсионированной:
// авто-миграция пропускается, чтобы не пытаться применить всю историю к
// существующей схеме (например, инициализированной из migrations/air.sql).
// Для версионированных БД миграции применяются под GET_LOCK, поэтому запуск
// нескольких реплик одновременно безопасен.
func runAutoMigrate(ctx context.Context, label string, conn *sql.DB) {
	if conn == nil {
		return
	}

	versioned, err := schemaVersioned(ctx, conn)
	if err != nil {
		logger.Fatal("AutoMigrate[%s]: не удалось проверить schema_migrations: %v", label, err)
	}
	if !versioned {
		logger.Warn("AutoMigrate[%s]: schema_migrations отсутствует — БД не версионирована, миграция пропущена", label)
		return
	}

	runner := migrate.New(conn)
	before, dirty, err := runner.Version(ctx)
	if err != nil {
		logger.Fatal("AutoMigrate[%s]: не удалось прочитать версию схемы: %v", label, err)
	}
	if dirty {
		logger.Fatal("AutoMigrate[%s]: в schema_migrations есть незавершённая (dirty) миграция", label)
	}

	applied, err := runner.Up(ctx)
	if err != nil {
		logger.Fatal("AutoMigrate[%s]: ошибка применения миграций (текущая версия %d): %v", label, before, err)
	}

	after, _, versionErr := runner.Version(ctx)
	if versionErr != nil {
		logger.Warn("AutoMigrate[%s]: применено %d миграций, но не удалось прочитать новую версию: %v", label, applied, versionErr)
		return
	}
	if applied == 0 {
		logger.Info("AutoMigrate[%s]: схема актуальна (версия %d)", label, after)
		return
	}
	logger.Info("AutoMigrate[%s]: применено %d миграций, версия %d → %d", label, applied, before, after)
}

func schemaVersioned(ctx context.Context, conn *sql.DB) (bool, error) {
	var count int
	err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM information_schema.tables
		WHERE table_schema = DATABASE() AND table_name = 'schema_migrations'`).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}
