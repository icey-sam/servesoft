package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
)

/*
Migration represents a single versioned database change.
Id is typically a timestamp + name, e.g. "20261220170000_create_users".
*/
type Migration struct {
	Id   string
	Up   string
	Down string
}

func (q Query) ensureMigrationsTable(ctx context.Context) error {
	var stmt string
	if q.Dialect == DialectPostgres {
		stmt = `CREATE TABLE IF NOT EXISTS schema_migrations (
			id VARCHAR(255) PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);`
	} else {
		stmt = `CREATE TABLE IF NOT EXISTS schema_migrations (
			id VARCHAR(255) PRIMARY KEY,
			applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`
	}
	_, err := q.Conn.ExecContext(ctx, stmt)
	return err
}

func (q Query) appliedMigrations(ctx context.Context) (map[string]bool, error) {
	rows, err := q.Conn.QueryContext(ctx, "SELECT id FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		applied[id] = true
	}
	return applied, rows.Err()
}

/*
MigrateUp runs all pending migrations in ascending Id order.
Each migration executes inside its own transaction.
*/
func (q Query) MigrateUp(ctx context.Context, migrations []Migration) error {
	if err := q.checkConn(false, nil); err != nil {
		return err
	}
	if err := q.ensureMigrationsTable(ctx); err != nil {
		return err
	}

	applied, err := q.appliedMigrations(ctx)
	if err != nil {
		return err
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].Id < migrations[j].Id
	})

	for _, m := range migrations {
		if applied[m.Id] {
			continue
		}

		tx, err := q.Conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, m.Up); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("db: migration %s up failed: %w", m.Id, err)
		}

		insertStmt := fmt.Sprintf("INSERT INTO schema_migrations (id, applied_at) VALUES (%s, %s)", q.placeholder(1), q.placeholder(2))
		if _, err := tx.ExecContext(ctx, insertStmt, m.Id, time.Now().UTC()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("db: failed to record migration %s: %w", m.Id, err)
		}

		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

/*
MigrateDown rolls back the single most recently applied migration.
*/
func (q Query) MigrateDown(ctx context.Context, migrations []Migration) error {
	if err := q.checkConn(false, nil); err != nil {
		return err
	}
	if err := q.ensureMigrationsTable(ctx); err != nil {
		return err
	}

	var lastID string
	err := q.Conn.QueryRowContext(ctx, "SELECT id FROM schema_migrations ORDER BY id DESC LIMIT 1").Scan(&lastID)
	if err != nil {
		return fmt.Errorf("db: no migration to revert: %w", err)
	}

	var target *Migration
	for i := range migrations {
		if migrations[i].Id == lastID {
			target = &migrations[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("db: migration %s not found in provided slice", lastID)
	}

	tx, err := q.Conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, target.Down); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("db: migration %s down failed: %w", target.Id, err)
	}

	deleteStmt := fmt.Sprintf("DELETE FROM schema_migrations WHERE id = %s", q.placeholder(1))
	if _, err := tx.ExecContext(ctx, deleteStmt, target.Id); err != nil {
		_ = tx.Rollback()
		return err
	}

	return tx.Commit()
}

/*
GenerateMigration diffs the provided model structs against the live database schema
and writes timestamped <id>.up.sql and <id>.down.sql files into dir.
It derives table names and column names using the same conventions as utility.ToMap.
*/
func (q Query) GenerateMigration(ctx context.Context, name, dir string, models ...any) (string, error) {
	if err := q.checkConn(false, nil); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("db: failed to create migrations dir: %w", err)
	}

	existing, err := q.loadSchemaColumns(ctx)
	if err != nil {
		return "", err
	}

	var upStmts []string
	var fkUpStmts []string
	var fkDownStmts []string
	var downStmts []string

	for _, model := range models {
		ty := reflect.TypeOf(model)
		if ty.Kind() == reflect.Pointer {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct {
			return "", fmt.Errorf("db: model must be a struct or pointer to struct, got %s", ty.Kind())
		}

		tableName := strings.ToLower(ty.Name())
		cols := q.structToColumns(ty)

		existingCols, tableExists := existing[tableName]
		if !tableExists {
			upStmts = append(upStmts, q.buildCreateFromCols(tableName, cols))
			downStmts = append(downStmts, fmt.Sprintf("DROP TABLE IF EXISTS %s;", tableName))

			// Queue FKs for pass 2
			for _, c := range cols {
				if c.fk != "" {
					cName := fkConstraintName(tableName, c.name)
					fkUpStmts = append(fkUpStmts, fmt.Sprintf(
						"ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s;",
						tableName, cName, c.name, c.fk,
					))
					fkDownStmts = append(fkDownStmts, q.buildDropFKStmt(tableName, cName))
				}
			}
			continue
		}

		for _, c := range cols {
			if _, ok := existingCols[strings.ToLower(c.name)]; !ok {
				if c.hasNotNull && !c.hasDefault {
					return "", fmt.Errorf(
						"db: column %s.%s is NOT NULL without a default; add default:<val> to safely ALTER existing table",
						tableName, c.name,
					)
				}
				upStmts = append(upStmts, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s;", tableName, c.name, c.sqlType))
				downStmts = append(downStmts, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", tableName, c.name))

				// Queue FKs for pass 2
				if c.fk != "" {
					cName := fkConstraintName(tableName, c.name)
					fkUpStmts = append(fkUpStmts, fmt.Sprintf(
						"ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s;",
						tableName, cName, c.name, c.fk,
					))
					fkDownStmts = append(fkDownStmts, q.buildDropFKStmt(tableName, cName))
				}
			}
		}
	}

	// Pass 2: add FKs after all tables/columns exist; drop FKs before tables/columns on rollback
	upStmts = append(upStmts, fkUpStmts...)
	downStmts = append(fkDownStmts, downStmts...)

	if len(upStmts) == 0 {
		return "", nil
	}

	id := fmt.Sprintf("%s_%s", time.Now().UTC().Format("20060102150405"), strings.ToLower(strings.ReplaceAll(name, " ", "_")))
	upPath := filepath.Join(dir, id+".up.sql")
	downPath := filepath.Join(dir, id+".down.sql")

	if err := os.WriteFile(upPath, []byte(strings.Join(upStmts, "\n\n")+"\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(downPath, []byte(strings.Join(downStmts, "\n\n")+"\n"), 0o644); err != nil {
		return "", err
	}

	return id, nil
}

func fkConstraintName(table, col string) string {
	return fmt.Sprintf("fk_%s_%s", strings.ToLower(table), strings.ToLower(col))
}

func (q Query) buildDropFKStmt(table, constraintName string) string {
	if q.Dialect == DialectPostgres {
		return fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s;", table, constraintName)
	}
	return fmt.Sprintf("ALTER TABLE %s DROP FOREIGN KEY %s;", table, constraintName)
}

/*
LoadMigrations reads all .up.sql files in dir, pairs each with its matching
.down.sql file if present, and returns them sorted in ascending Id order.
*/
func LoadMigrations(dir string) ([]Migration, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("db: failed to read migrations dir %q: %w", dir, err)
	}

	var migrations []Migration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".up.sql") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".up.sql")
		upBytes, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("db: failed to read up migration %q: %w", entry.Name(), err)
		}

		downPath := filepath.Join(dir, id+".down.sql")
		downBytes, err := os.ReadFile(downPath)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("db: failed to read down migration %q: %w", downPath, err)
		}

		migrations = append(migrations, Migration{
			Id:   id,
			Up:   string(upBytes),
			Down: string(downBytes),
		})
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].Id < migrations[j].Id
	})

	return migrations, nil
}

/*
MigrateResult records the outcome of migrating a single named database.
*/
type MigrateResult struct {
	Name string
	Err  error
}

/*
MigrateSeveralDbs generates a migration by diffing models against refConn,
loads all migrations from dir, and applies them to every database in dbs.
It returns the generated migration ID (empty if no schema changes were detected),
a per-database result slice, and any error encountered during generate or load.
*/
func MigrateSeveralDbs(
	ctx context.Context,
	refConn *sql.DB,
	dbs map[string]*sql.DB,
	dialect Dialect,
	pkColumn string,
	name string,
	dir string,
	models ...any,
) (string, []MigrateResult, error) {
	refQuery := Query{
		Conn:     refConn,
		Dialect:  dialect,
		PKColumn: pkColumn,
	}

	/* 1. Generate migration files from the reference DB */
	generatedID, err := refQuery.GenerateMigration(ctx, name, dir, models...)
	if err != nil {
		return "", nil, err
	}

	/* 2. Load all migrations from disk (includes any previously generated files) */
	migrations, err := LoadMigrations(dir)
	if err != nil {
		return generatedID, nil, err
	}

	/* 3. Migrate up on every target database */
	results := make([]MigrateResult, 0, len(dbs))
	for dbName, conn := range dbs {
		q := Query{
			Conn:     conn,
			Dialect:  dialect,
			PKColumn: pkColumn,
		}

		results = append(results, MigrateResult{
			Name: dbName,
			Err:  q.MigrateUp(ctx, migrations),
		})
	}

	return generatedID, results, nil
}

type colDef struct {
	name       string
	sqlType    string
	fk         string
	hasNotNull bool
	hasDefault bool
}

/*
structToColumns mirrors json.Marshal field naming (json tag first, else field name)
and maps Go field types to SQL column types for the active dialect.
*/
func (q Query) structToColumns(ty reflect.Type) []colDef {
	pk := strings.ToLower(q.pkCol())
	cols := make([]colDef, 0, ty.NumField())

	for i := 0; i < ty.NumField(); i++ {
		f := ty.Field(i)
		if !f.IsExported() {
			continue
		}

		colName := f.Name
		if tag := f.Tag.Get("json"); tag != "" {
			if parts := strings.Split(tag, ","); parts[0] != "" && parts[0] != "-" {
				colName = parts[0]
			} else if parts[0] == "-" {
				continue
			}
		}

		isPK := strings.ToLower(colName) == pk
		sqlType := q.goTypeToSQL(f.Type, isPK)

		var hasNotNull, hasDefault bool
		if !isPK {
			if dbTag := f.Tag.Get("db"); dbTag != "" {
				var constraints string
				constraints, hasNotNull, hasDefault = q.parseDBTagConstraints(dbTag)
				sqlType += constraints
			}
		}

		cols = append(cols, colDef{
			name:       colName,
			sqlType:    sqlType,
			fk:         strings.TrimSpace(f.Tag.Get("fk")),
			hasNotNull: hasNotNull,
			hasDefault: hasDefault,
		})
	}
	return cols
}

func (q Query) goTypeToSQL(t reflect.Type, isPK bool) string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if isPK {
		if q.Dialect == DialectPostgres {
			return "BIGSERIAL PRIMARY KEY"
		}
		return "BIGINT AUTO_INCREMENT PRIMARY KEY"
	}

	if t == reflect.TypeFor[time.Time]() {
		if q.Dialect == DialectPostgres {
			return "TIMESTAMPTZ"
		}
		return "TIMESTAMP NULL"
	}

	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "BIGINT"
	case reflect.Float32, reflect.Float64:
		return "DOUBLE PRECISION"
	case reflect.Bool:
		return "BOOLEAN"
	default:
		return "VARCHAR(255)"
	}
}

func (q Query) buildCreateFromCols(table string, cols []colDef) string {
	defs := make([]string, len(cols))
	for i, c := range cols {
		defs[i] = fmt.Sprintf("%s %s", c.name, c.sqlType)
	}
	return q.buildCreateStmt(table, defs...)
}

func (q Query) loadSchemaColumns(ctx context.Context) (map[string]map[string]bool, error) {
	var stmt string
	if q.Dialect == DialectPostgres {
		stmt = `SELECT table_name, column_name FROM information_schema.columns WHERE table_schema = 'public'`
	} else {
		stmt = `SELECT table_name, column_name FROM information_schema.columns WHERE table_schema = DATABASE()`
	}

	rows, err := q.Conn.QueryContext(ctx, stmt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	schema := make(map[string]map[string]bool)
	for rows.Next() {
		var tbl, col string
		if err := rows.Scan(&tbl, &col); err != nil {
			return nil, err
		}
		tbl = strings.ToLower(tbl)
		col = strings.ToLower(col)
		if schema[tbl] == nil {
			schema[tbl] = make(map[string]bool)
		}
		schema[tbl][col] = true
	}
	return schema, rows.Err()
}

func (q Query) parseDBTagConstraints(tag string) (constraints string, hasNotNull, hasDefault bool) {
	var parts []string
	// Use ";" as delimiter so CHECK (... IN ('a', 'b')) expressions with commas stay intact.
	for _, raw := range strings.Split(tag, ";") {
		directive := strings.TrimSpace(raw)
		if directive == "" {
			continue
		}
		lower := strings.ToLower(directive)

		switch {
		case lower == "not_null" || lower == "notnull":
			hasNotNull = true
			parts = append(parts, "NOT NULL")
		case lower == "unique":
			parts = append(parts, "UNIQUE")
		case strings.HasPrefix(lower, "default:"):
			hasDefault = true
			val := strings.TrimSpace(directive[len("default:"):])
			if val != "" {
				val = q.normalizeDefaultExpr(val)
				parts = append(parts, "DEFAULT "+val)
			}
		case strings.HasPrefix(lower, "check:"):
			expr := strings.TrimSpace(directive[len("check:"):])
			if expr != "" {
				parts = append(parts, fmt.Sprintf("CHECK (%s)", expr))
			}
		}
	}
	if len(parts) == 0 {
		return "", hasNotNull, hasDefault
	}
	return " " + strings.Join(parts, " "), hasNotNull, hasDefault
}

func (q Query) normalizeDefaultExpr(val string) string {
	switch strings.ToLower(val) {
	case "now()", "current_timestamp":
		if q.Dialect == DialectPostgres {
			return "NOW()"
		}
		return "CURRENT_TIMESTAMP"
	case "true":
		if q.Dialect == DialectPostgres {
			return "true"
		}
		return "1"
	case "false":
		if q.Dialect == DialectPostgres {
			return "false"
		}
		return "0"
	default:
		return val
	}
}
