package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ikermy/air-common/v2/pkg/migrate"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// userAPIKeyProviders — полный список провайдеров, для которых хранятся
// пользовательские API-ключи. Должен соответствовать comdom.AllProviders.
const userAPIKeyProviders = "'openai','mistral','google','elevenlabs','deepseek'"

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

	ensureUserAPIKeyProviderEnum(ctx, label, conn)

	versioned, err := schemaVersioned(ctx, conn)
	if err != nil {
		logger.Fatalf("AutoMigrate[%s]: не удалось проверить schema_migrations: %v", label, err)
	}
	if !versioned {
		logger.Warn("AutoMigrate[%s]: schema_migrations отсутствует — БД не версионирована, миграция пропущена", label)
		return
	}

	runner := migrate.New(conn)
	before, dirty, err := runner.Version(ctx)
	if err != nil {
		logger.Fatalf("AutoMigrate[%s]: не удалось прочитать версию схемы: %v", label, err)
	}
	if dirty {
		logger.Fatalf("AutoMigrate[%s]: в schema_migrations есть незавершённая (dirty) миграция", label)
	}

	repairAppliedChecksums(ctx, label, conn)

	applied, err := runner.Up(ctx)
	if err != nil {
		logger.Fatalf("AutoMigrate[%s]: ошибка применения миграций (текущая версия %d): %v", label, before, err)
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

// ensureUserAPIKeyProviderEnum расширяет legacy-ENUM в user_api_keys.Provider
// до всех актуальных провайдеров. В air-common v2.2.0 миграция добавляет
// DeepSeek в model_providers/gpt_models, но оставляет старый ENUM, из-за чего
// сохранение ключа падает с "Data truncated for column 'Provider'".
func ensureUserAPIKeyProviderEnum(ctx context.Context, label string, conn *sql.DB) {
	var (
		columnType string
		charset    sql.NullString
		collation  sql.NullString
	)
	err := conn.QueryRowContext(ctx, `
		SELECT COLUMN_TYPE, CHARACTER_SET_NAME, COLLATION_NAME
		FROM information_schema.columns
		WHERE table_schema = DATABASE()
		  AND table_name = 'user_api_keys'
		  AND column_name = 'Provider'`).Scan(&columnType, &charset, &collation)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		logger.Fatalf("AutoMigrate[%s]: не удалось прочитать тип user_api_keys.Provider: %v", label, err)
	}
	if !strings.HasPrefix(strings.ToLower(columnType), "enum(") {
		return
	}
	if strings.Contains(columnType, "'deepseek'") {
		return
	}

	charsetClause := ""
	if charset.Valid && charset.String != "" {
		charsetClause = fmt.Sprintf(" CHARACTER SET %s", charset.String)
		if collation.Valid && collation.String != "" {
			charsetClause += fmt.Sprintf(" COLLATE %s", collation.String)
		}
	}
	stmt := fmt.Sprintf(
		"ALTER TABLE `user_api_keys` MODIFY `Provider` ENUM(%s)%s NOT NULL",
		userAPIKeyProviders, charsetClause,
	)
	if _, err := conn.ExecContext(ctx, stmt); err != nil {
		logger.Fatalf("AutoMigrate[%s]: не удалось расширить ENUM user_api_keys.Provider: %v", label, err)
	}
	logger.Info("AutoMigrate[%s]: user_api_keys.Provider расширен до %s", label, userAPIKeyProviders)
}

// repairAppliedChecksums выравнивает checksum уже применённых миграций с
// встроенными в текущую версию air-common. schema_migrations на старых
// установках может содержать checksum от другой сборки/клона миграции (в т.ч.
// отличие CRLF/LF или правки файла после релиза); без этого runner.Up падает
// на "checksum mismatch" и не даёт применить новые миграции. Сама схема уже
// помечена как применённая, поэтому безопасно обновляем только метаданные.
func repairAppliedChecksums(ctx context.Context, label string, conn *sql.DB) {
	migrations, err := migrate.Load()
	if err != nil {
		logger.Fatalf("AutoMigrate[%s]: не удалось загрузить встроенные миграции: %v", label, err)
	}
	expected := make(map[int64]migrate.Migration, len(migrations))
	for _, m := range migrations {
		expected[m.Version] = m
	}

	rows, err := conn.QueryContext(ctx, `SELECT version, checksum FROM schema_migrations WHERE dirty = 0`)
	if err != nil {
		logger.Fatalf("AutoMigrate[%s]: не удалось прочитать checksum миграций: %v", label, err)
	}

	type fix struct {
		version int64
		name    string
		old     string
		current string
	}
	var fixes []fix
	for rows.Next() {
		var (
			version  int64
			checksum string
		)
		if err := rows.Scan(&version, &checksum); err != nil {
			_ = rows.Close()
			logger.Fatalf("AutoMigrate[%s]: не удалось разобрать checksum миграции: %v", label, err)
		}
		m, ok := expected[version]
		if !ok || m.Checksum == checksum {
			continue
		}
		fixes = append(fixes, fix{version: version, name: m.Name, old: checksum, current: m.Checksum})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		logger.Fatalf("AutoMigrate[%s]: ошибка чтения checksum миграций: %v", label, err)
	}
	_ = rows.Close()

	for _, f := range fixes {
		logger.Warn("AutoMigrate[%s]: checksum миграции %d (%s) изменился (%s → %s), обновляю метаданные",
			label, f.version, f.name, f.old, f.current)
		if _, err := conn.ExecContext(ctx,
			`UPDATE schema_migrations SET checksum = ? WHERE version = ?`,
			f.current, f.version); err != nil {
			logger.Fatalf("AutoMigrate[%s]: не удалось обновить checksum миграции %d: %v", label, f.version, err)
		}
	}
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
