package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/icey-sam/servesoft/v2/utility"
)

var (
	errNilConn = errors.New("db: nil database connection")
	errNilTx   = errors.New("db: nil transaction")
)

type Dialect uint8

const (
	DialectMySQL Dialect = iota
	DialectPostgres
)

type OrderDir string

const (
	ASC  OrderDir = "ASC"
	DESC OrderDir = "DESC"
)

type buildMode uint8

const (
	modeDefault buildMode = iota
	modeCount
	modeExists
)

type Completer interface {
	/*
		- 	specify columns to select
	*/
	Select(columns ...string) Completer
	/*
		 *	set update data
		- 	m equals struct matching db relation
	*/
	Set(m map[string]interface{}) Completer
	/*
		- 	execute non returning query like update and delete
	*/
	Apply() error
	/*
		- 	execute non returning query like update and delete with context
	*/
	ApplyCtx(ctx context.Context) error
	/*
		- 	execute non returning query like update and delete with context in a transaction
	*/
	TxApplyCtx(ctx context.Context, tx *sql.Tx) error
	/*
		- 	execute select or queries returning many rows
	*/
	Many(i interface{}) error
	/*
		- 	execute select or queries returning many rows with context
	*/
	ManyCtx(ctx context.Context, i interface{}) error
	/*
		- 	execute select or queries returning many rows with context in a transaction
	*/
	TxManyCtx(ctx context.Context, tx *sql.Tx, i interface{}) error
	/*
		- 	execute select scan into provided interface
	*/
	One(i interface{}) error
	/*
		- 	execute select scan into provided interface with context
	*/
	OneCtx(ctx context.Context, i interface{}) error
	/*
		- 	execute select scan into provided interface with context in a transaction
	*/
	TxOneCtx(ctx context.Context, tx *sql.Tx, i interface{}) error
	/*
		 *	where condition
		 *	could be map[string]interface{} or []map[string]interface{}
		-  e.g. map[string]interface{ "id": 1 }
	*/
	Where(any) Completer
	/*
		- 	or condition (combines with previous conditions via OR)
	*/
	Or(any) Completer
	/*
		- 	not condition (negates condition)
	*/
	Not(any) Completer
	/*
		- 	perform query for values in list
	*/
	In(field string, values []interface{}) Completer
	/*
		- 	order query results
	*/
	Order(field string, dir OrderDir) Completer
	/*
		- limit query result
	*/
	Take(limit int64) Completer
	/*
		- offset query result
	*/
	Skip(offset int64) Completer
	/*
		- execute count query returning int64
	*/
	Count() (int64, error)
	/*
		- execute count query returning int64 with context
	*/
	CountCtx(ctx context.Context) (int64, error)
	/*
		- execute count query returning int64 with context in a transaction
	*/
	TxCountCtx(ctx context.Context, tx *sql.Tx) (int64, error)
	/*
		- execute exists check returning bool
	*/
	Exists() (bool, error)
	/*
		- execute exists check returning bool with context
	*/
	ExistsCtx(ctx context.Context) (bool, error)
	/*
		- execute exists check returning bool with context in a transaction
	*/
	TxExistsCtx(ctx context.Context, tx *sql.Tx) (bool, error)
}

type queryKind uint8

const (
	kindSelect queryKind = iota
	kindUpdate
	kindDelete
)

type fieldCond struct {
	field string
	value interface{}
}

type sqlClause struct {
	orBranches [][]fieldCond // used by Where() / Or() / Not()
	inField    string        // used by In()
	inValues   []interface{} // used by In()
	rawSQL     string        // used for parameterless expressions like "1=0"
	isOr       bool          // flag if this clause should be joined with OR
	isNot      bool          // flag if this clause should be negated (NOT)
}

type orderClause struct {
	field string
	dir   OrderDir
}

type partialQuery struct {
	err        error
	kind       queryKind
	table      string
	columns    []string // added for custom column selection
	setData    map[string]interface{}
	conditions []sqlClause
	orderings  []orderClause
	hasLimit   bool
	limit      int64
	hasOffset  bool
	offset     int64
	query      Query
	data       map[string]interface{}
}

type Query struct {
	Conn    *sql.DB
	Dialect Dialect
	// Optional primary key column for PostgreSQL Insert RETURNING (defaults to "id")
	PKColumn       string
	PkDefaultValue any
	Debug          bool
	DebugFunc      func(stmt string, args []interface{}, err error)
}

func (q Query) logQuery(stmt string, args []interface{}, err error) {
	if !q.Debug {
		return
	}
	if q.DebugFunc != nil {
		q.DebugFunc(stmt, args, err)
		return
	}
	if args != nil {
		fmt.Printf("[DB DEBUG] %s | args: %v | err: %v\n", stmt, args, err)
	} else {
		fmt.Printf("[DB DEBUG] %s | err: %v\n", stmt, err)
	}
}

func (q Query) checkConn(useTx bool, tx *sql.Tx) error {
	if useTx {
		if tx == nil {
			return errNilTx
		}
		return nil
	}
	if q.Conn == nil {
		return errNilConn
	}
	return nil
}

func (q Query) placeholder(n int) string {
	if q.Dialect == DialectPostgres {
		return fmt.Sprintf("$%d", n)
	}
	return "?"
}

func (q Query) pkCol() string {
	if q.PKColumn != "" {
		return q.PKColumn
	}
	return "id"
}

func (q Query) pkDefVal() any {
	if q.PkDefaultValue != nil {
		return q.PkDefaultValue
	}
	return 0
}

func (q Query) isDefaultPK(k string, v interface{}) bool {
	return q.Dialect == DialectPostgres &&
		strings.EqualFold(k, q.pkCol()) &&
		fmt.Sprint(v) == fmt.Sprint(q.pkDefVal())
}

func (q Query) isZeroTime(v interface{}) bool {
	switch t := v.(type) {
	case time.Time:
		return t.IsZero()
	case *time.Time:
		return t == nil || t.IsZero()
	default:
		return false
	}
}

func (q Query) shouldSkipInsertValue(k string, v interface{}) bool {
	return q.isDefaultPK(k, v) || q.isZeroTime(v)
}

var identifierPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*(\.[a-zA-Z_][a-zA-Z0-9_]*)*$`)

func (q Query) validateIdentifier(name string) error {
	if !identifierPattern.MatchString(name) {
		return fmt.Errorf("invalid SQL identifier: %q", name)
	}
	return nil
}

func (q Query) validateInsertIdentifiers(
	table string,
	columns []string,
) error {
	if err := q.validateIdentifier(table); err != nil {
		return fmt.Errorf("invalid table name: %w", err)
	}

	for _, column := range columns {
		if err := q.validateIdentifier(column); err != nil {
			return fmt.Errorf("invalid column name %q: %w", column, err)
		}
	}

	return nil
}

func (p *partialQuery) validateBuildIdentifiers() error {
	if err := p.query.validateIdentifier(p.table); err != nil {
		return fmt.Errorf("invalid table name: %w", err)
	}

	for _, column := range p.columns {
		if column == "*" {
			continue
		}
		if err := p.query.validateIdentifier(column); err != nil {
			return fmt.Errorf("invalid selected column: %w", err)
		}
	}

	for column := range p.setData {
		if err := p.query.validateIdentifier(column); err != nil {
			return fmt.Errorf("invalid update column: %w", err)
		}
	}

	for _, c := range p.conditions {
		if c.rawSQL != "" {
			continue
		}

		if c.inField != "" {
			if err := p.query.validateIdentifier(c.inField); err != nil {
				return fmt.Errorf("invalid IN column: %w", err)
			}
		}

		for _, branch := range c.orBranches {
			for _, cond := range branch {
				if err := p.query.validateIdentifier(cond.field); err != nil {
					return fmt.Errorf("invalid condition column: %w", err)
				}
			}
		}
	}

	for _, ord := range p.orderings {
		if err := p.query.validateIdentifier(ord.field); err != nil {
			return fmt.Errorf("invalid order column: %w", err)
		}
	}

	return nil
}

func (p *partialQuery) build(forceLimitOne bool, mode buildMode) (string, []interface{}, error) {
	if p.err != nil {
		return "", nil, p.err
	}

	if err := p.validateBuildIdentifiers(); err != nil {
		return "", nil, err
	}

	var sb strings.Builder
	var args []interface{}
	paramIdx := 1

	switch p.kind {
	case kindSelect:
		cols := "*"
		switch mode {
		case modeCount:
			cols = "COUNT(*)"
		case modeExists:
			cols = "1"
		default:
			if len(p.columns) > 0 {
				cols = strings.Join(p.columns, ", ")
			}
		}
		fmt.Fprintf(&sb, "SELECT %s FROM %s", cols, p.table)
	case kindUpdate:
		if len(p.setData) == 0 {
			return "", nil, fmt.Errorf("update query requires Set() data")
		}
		if len(p.conditions) == 0 {
			return "", nil, fmt.Errorf("unsafe update blocked: missing Where() or In() condition")
		}
		fmt.Fprintf(&sb, "UPDATE %s SET ", p.table)
		for i, k := range utility.SortKeys(p.setData) {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, "%s=%s", k, p.query.placeholder(paramIdx))
			args = append(args, p.setData[k])
			paramIdx++
		}
	case kindDelete:
		if len(p.conditions) == 0 {
			return "", nil, fmt.Errorf("unsafe delete blocked: missing Where() or In() condition")
		}
		fmt.Fprintf(&sb, "DELETE FROM %s", p.table)
	}

	if len(p.conditions) > 0 {
		sb.WriteString(" WHERE ")
		for i, c := range p.conditions {
			if i > 0 {
				if c.isOr {
					sb.WriteString(" OR ")
				} else {
					sb.WriteString(" AND ")
				}
			}
			if c.isNot {
				sb.WriteString("NOT ")
			}
			sb.WriteByte('(')

			switch {
			case c.rawSQL != "":
				sb.WriteString(c.rawSQL)

			case len(c.inValues) > 0:
				fmt.Fprintf(&sb, "%s IN(", c.inField)
				for j, v := range c.inValues {
					if j > 0 {
						sb.WriteString(", ")
					}
					sb.WriteString(p.query.placeholder(paramIdx))
					args = append(args, v)
					paramIdx++
				}
				sb.WriteByte(')')

			case len(c.orBranches) > 0:
				multiBranch := len(c.orBranches) > 1
				for bIdx, branch := range c.orBranches {
					if bIdx > 0 {
						sb.WriteString(" OR ")
					}
					if multiBranch {
						sb.WriteByte('(')
					}
					for kIdx, cond := range branch {
						if kIdx > 0 {
							sb.WriteString(" AND ")
						}
						if cond.value == nil {
							if c.isNot {
								fmt.Fprintf(&sb, "%s IS NOT NULL", cond.field)
							} else {
								fmt.Fprintf(&sb, "%s IS NULL", cond.field)
							}
							continue
						}
						fmt.Fprintf(&sb, "%s=%s", cond.field, p.query.placeholder(paramIdx))
						args = append(args, cond.value)
						paramIdx++
					}
					if multiBranch {
						sb.WriteByte(')')
					}
				}
			}

			sb.WriteByte(')')
		}
	}

	if len(p.orderings) > 0 && p.kind == kindSelect && mode == modeDefault {
		sb.WriteString(" ORDER BY ")
		for i, ord := range p.orderings {
			if i > 0 {
				sb.WriteString(", ")
			}
			dir := ASC
			if ord.dir == DESC {
				dir = DESC
			}
			fmt.Fprintf(&sb, "%s %s", ord.field, dir)
		}
	}

	if forceLimitOne || mode == modeExists {
		sb.WriteString(" LIMIT 1")
	} else if p.hasLimit && mode == modeDefault {
		fmt.Fprintf(&sb, " LIMIT %d", p.limit)
	}

	if p.hasOffset && p.kind == kindSelect && mode == modeDefault {
		fmt.Fprintf(&sb, " OFFSET %d", p.offset)
	}

	sb.WriteByte(';')
	return sb.String(), args, nil
}

func (q Query) buildCreateStmt(name string, definition ...string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "CREATE TABLE IF NOT EXISTS %s(\n", name)
	for i, def := range definition {
		sb.WriteByte(' ')
		sb.WriteString(def)
		if i+1 < len(definition) {
			sb.WriteString(",\n")
		} else {
			sb.WriteString("\n);")
		}
	}
	return sb.String()
}

// create table
func (q Query) Create(name string, definition ...string) error {
	if err := q.checkConn(false, nil); err != nil {
		return err
	}
	if err := q.validateIdentifier(name); err != nil {
		return err
	}
	_, err := q.Conn.Exec(q.buildCreateStmt(name, definition...))
	return err
}

// create table with context
func (q Query) CreateCtx(ctx context.Context, name string, definition ...string) error {
	if err := q.checkConn(false, nil); err != nil {
		return err
	}
	if err := q.validateIdentifier(name); err != nil {
		return err
	}
	_, err := q.Conn.ExecContext(ctx, q.buildCreateStmt(name, definition...))
	return err
}

// tx create table with context
func (q Query) TxCreateCtx(ctx context.Context, tx *sql.Tx, name string, definition ...string) error {
	if err := q.checkConn(true, tx); err != nil {
		return err
	}
	if err := q.validateIdentifier(name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, q.buildCreateStmt(name, definition...))
	return err
}

func (q Query) execInsert(ctx context.Context, useTx bool, tx *sql.Tx, i interface{}) (int64, error) {
	if err := q.checkConn(useTx, tx); err != nil {
		return 0, err
	}
	stmt, values, err := q.prepareInsert(i)
	if err != nil {
		q.logQuery("", nil, err)
		return 0, err
	}

	if q.Dialect == DialectPostgres {
		if err := q.validateIdentifier(q.pkCol()); err != nil {
			return 0, err
		}
		retStmt := fmt.Sprintf("%s RETURNING %s", stmt, q.pkCol())
		var lastId int64
		var row *sql.Row
		if useTx {
			row = tx.QueryRowContext(ctx, retStmt, values...)
		} else {
			row = q.Conn.QueryRowContext(ctx, retStmt, values...)
		}
		err = row.Scan(&lastId)
		q.logQuery(retStmt, values, err)
		if err != nil {
			return 0, err
		}
		return lastId, nil
	}

	var res sql.Result
	if useTx {
		res, err = tx.ExecContext(ctx, stmt, values...)
	} else {
		res, err = q.Conn.ExecContext(ctx, stmt, values...)
	}
	q.logQuery(stmt, values, err)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// insert into table
func (q Query) Insert(i interface{}) (int64, error) {
	return q.execInsert(context.Background(), false, nil, i)
}

// insert into table with context
func (q Query) InsertCtx(ctx context.Context, i interface{}) (int64, error) {
	return q.execInsert(ctx, false, nil, i)
}

// TX insert into table with context
func (q Query) TxInsertCtx(ctx context.Context, tx *sql.Tx, i interface{}) (int64, error) {
	return q.execInsert(ctx, true, tx, i)
}

func (q Query) prepareInsertMany(items interface{}) (string, []interface{}, error) {
	m, _, name, err := utility.ToMapArray(items)
	if err != nil || len(m) == 0 {
		return "", nil, err
	}

	// Keep only columns that have at least one non-skipped value across all rows
	sorted := utility.SortKeys(m[0])

	if err := q.validateInsertIdentifiers(name, sorted); err != nil {
		return "", nil, err
	}

	rawKeys := make([]string, 0, len(sorted))
	for _, k := range sorted {
		for _, row := range m {
			if !q.shouldSkipInsertValue(k, row[k]) {
				rawKeys = append(rawKeys, k)
				break
			}
		}
	}

	if len(rawKeys) == 0 {
		return "", nil, fmt.Errorf("db: cannot insert into %q with no non-nil fields", name)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "INSERT INTO %s (%s) VALUES ", name, strings.Join(rawKeys, ", "))

	values := make([]interface{}, 0, len(m)*len(rawKeys))
	paramIdx := 1
	for i := range m {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteByte('(')
		for j, k := range rawKeys {
			if j > 0 {
				sb.WriteString(", ")
			}
			v := m[i][k]
			if !q.shouldSkipInsertValue(k, v) {
				sb.WriteString(q.placeholder(paramIdx))
				values = append(values, v)
				paramIdx++
			} else {
				sb.WriteString("DEFAULT")
			}
		}
		sb.WriteByte(')')
	}

	return sb.String(), values, nil
}

func (q Query) execInsertMany(ctx context.Context, useTx bool, tx *sql.Tx, items interface{}) (int64, error) {
	if err := q.checkConn(useTx, tx); err != nil {
		return 0, err
	}
	stmt, values, err := q.prepareInsertMany(items)
	if err != nil || stmt == "" {
		q.logQuery("", nil, err)
		return 0, err
	}

	var res sql.Result
	if useTx {
		res, err = tx.ExecContext(ctx, stmt, values...)
	} else {
		res, err = q.Conn.ExecContext(ctx, stmt, values...)
	}
	q.logQuery(stmt, values, err)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// TX insert many into table
func (q Query) TxInsertMany(tx *sql.Tx, items interface{}) (int64, error) {
	return q.execInsertMany(context.Background(), true, tx, items)
}

// insert many into table
func (q Query) InsertMany(items interface{}) (int64, error) {
	return q.execInsertMany(context.Background(), false, nil, items)
}

// TX insert many into table with context
func (q Query) TxInsertManyCtx(ctx context.Context, tx *sql.Tx, items interface{}) (int64, error) {
	return q.execInsertMany(ctx, true, tx, items)
}

func (q Query) prepareInsert(i interface{}) (string, []interface{}, error) {
	m, _, name, err := utility.ToMap(i)
	if err != nil {
		return "", nil, err
	}

	sorted := utility.SortKeys(m)

	if err := q.validateInsertIdentifiers(name, sorted); err != nil {
		return "", nil, err
	}

	keys := make([]string, 0, len(sorted))
	placeholders := make([]string, 0, len(sorted))
	values := make([]interface{}, 0, len(sorted))
	paramIdx := 1

	for _, k := range sorted {
		v := m[k]
		if q.shouldSkipInsertValue(k, v) {
			continue
		}
		keys = append(keys, k)
		placeholders = append(placeholders, q.placeholder(paramIdx))
		values = append(values, v)
		paramIdx++
	}

	if len(keys) == 0 {
		return "", nil, fmt.Errorf("db: cannot insert into %q with no non-nil fields", name)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", name, strings.Join(keys, ", "), strings.Join(placeholders, ", "))
	return stmt, values, nil
}

// set update data, implements Completer.
func (p *partialQuery) Set(m map[string]interface{}) Completer {
	if p.err != nil {
		return p
	}
	if p.setData == nil {
		p.setData = make(map[string]interface{}, len(m))
	}
	for k, v := range m {
		p.setData[k] = v
	}
	return p
}

func (p *partialQuery) execApply(ctx context.Context, useTx bool, tx *sql.Tx) error {
	if err := p.query.checkConn(useTx, tx); err != nil {
		return err
	}
	stmt, args, err := p.build(false, modeDefault)
	if err != nil {
		p.query.logQuery("", nil, err)
		return err
	}
	if useTx {
		_, err = tx.ExecContext(ctx, stmt, args...)
	} else {
		_, err = p.query.Conn.ExecContext(ctx, stmt, args...)
	}
	p.query.logQuery(stmt, args, err)
	return err
}

// Apply implements Completer.
func (p *partialQuery) Apply() error {
	return p.execApply(context.Background(), false, nil)
}

// Apply with context implements Completer.
func (p *partialQuery) ApplyCtx(ctx context.Context) error {
	return p.execApply(ctx, false, nil)
}

// TX Apply with context implements Completer.
func (p *partialQuery) TxApplyCtx(ctx context.Context, tx *sql.Tx) error {
	return p.execApply(ctx, true, tx)
}

func (p *partialQuery) execMany(ctx context.Context, useTx bool, tx *sql.Tx, i interface{}) error {
	stmt, args, err := p.build(false, modeDefault)
	if err != nil {
		return err
	}
	items, err := p.fetchData(ctx, useTx, tx, stmt, args...)
	if err != nil {
		return err
	}
	return utility.ToStructArray(items, i)
}

// Many implements Completer.
func (p *partialQuery) Many(i interface{}) error {
	return p.execMany(context.Background(), false, nil, i)
}

// Many with context implements Completer.
func (p *partialQuery) ManyCtx(ctx context.Context, i interface{}) error {
	return p.execMany(ctx, false, nil, i)
}

// TX Many with context implements Completer.
func (p *partialQuery) TxManyCtx(ctx context.Context, tx *sql.Tx, i interface{}) error {
	return p.execMany(ctx, true, tx, i)
}

func (p *partialQuery) execOne(ctx context.Context, useTx bool, tx *sql.Tx, i interface{}) error {
	stmt, args, err := p.build(true, modeDefault)
	if err != nil {
		return err
	}
	items, err := p.fetchData(ctx, useTx, tx, stmt, args...)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return fmt.Errorf("query did not return any result")
	}
	return utility.ToStruct(items[0], i)
}

// One implements Completer.
func (p *partialQuery) One(i interface{}) error {
	return p.execOne(context.Background(), false, nil, i)
}

// One with context implements Completer.
func (p *partialQuery) OneCtx(ctx context.Context, i interface{}) error {
	return p.execOne(ctx, false, nil, i)
}

// TX One with context implements Completer.
func (p *partialQuery) TxOneCtx(ctx context.Context, tx *sql.Tx, i interface{}) error {
	return p.execOne(ctx, true, tx, i)
}

func (p *partialQuery) addCondition(m any, isOr, isNot bool) Completer {
	if p.err != nil {
		return p
	}

	var list []map[string]interface{}
	switch v := m.(type) {
	case []map[string]interface{}:
		list = v
	case map[string]interface{}:
		list = []map[string]interface{}{v}
	default:
		p.err = fmt.Errorf("db: condition expects map[string]interface{} or []map[string]interface{}, got %T", m)
		return p
	}

	if len(list) == 0 {
		return p
	}

	var branches [][]fieldCond
	for _, conds := range list {
		if len(conds) == 0 {
			continue
		}
		keys := utility.SortKeys(conds)
		branch := make([]fieldCond, 0, len(keys))
		for _, k := range keys {
			branch = append(branch, fieldCond{field: k, value: conds[k]})
		}
		branches = append(branches, branch)
	}

	if len(branches) > 0 {
		p.conditions = append(p.conditions, sqlClause{orBranches: branches, isOr: isOr, isNot: isNot})
	}
	return p
}

// Where implements Completer.
func (p *partialQuery) Where(m any) Completer {
	return p.addCondition(m, false, false)
}

// Or implements Completer.
func (p *partialQuery) Or(m any) Completer {
	return p.addCondition(m, true, false)
}

// Not implements Completer.
func (p *partialQuery) Not(m any) Completer {
	return p.addCondition(m, false, true)
}

// Order implements Completer.
func (p *partialQuery) Order(field string, dir OrderDir) Completer {
	if p.err != nil {
		return p
	}
	p.orderings = append(p.orderings, orderClause{field: field, dir: dir})
	return p
}

// 2. In partialQuery.execCount():
func (p *partialQuery) execCount(ctx context.Context, useTx bool, tx *sql.Tx) (int64, error) {
	if p.kind != kindSelect {
		return 0, fmt.Errorf("db: Count is only supported on Find queries")
	}
	stmt, args, err := p.build(false, modeCount)
	if err != nil {
		return 0, err
	}
	items, err := p.fetchData(ctx, useTx, tx, stmt, args...)
	if err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, nil
	}
	for _, v := range items[0] {
		if v == nil {
			return 0, nil
		}
		switch val := v.(type) {
		case int64:
			return val, nil
		case int32:
			return int64(val), nil
		case int:
			return int64(val), nil
		case uint64:
			if val > math.MaxInt64 {
				return 0, fmt.Errorf("db: count overflow (%d)", val)
			}
			return int64(val), nil
		case float64:
			return int64(val), nil
		case []byte:
			return strconv.ParseInt(string(val), 10, 64)
		case string:
			return strconv.ParseInt(val, 10, 64)
		default:
			return 0, fmt.Errorf("db: unsupported count type %T", v)
		}
	}
	return 0, nil
}

// CountCtx implements Completer.
func (p *partialQuery) CountCtx(ctx context.Context) (int64, error) {
	return p.execCount(ctx, false, nil)
}

// TxCountCtx implements Completer.
func (p *partialQuery) TxCountCtx(ctx context.Context, tx *sql.Tx) (int64, error) {
	return p.execCount(ctx, true, tx)
}

// Count implements Completer.
func (p *partialQuery) Count() (int64, error) {
	return p.execCount(context.Background(), false, nil)
}

func (p *partialQuery) execExists(ctx context.Context, useTx bool, tx *sql.Tx) (bool, error) {
	if p.kind != kindSelect {
		return false, fmt.Errorf("db: Exists is only supported on Find queries")
	}
	stmt, args, err := p.build(true, modeExists)
	if err != nil {
		return false, err
	}
	items, err := p.fetchData(ctx, useTx, tx, stmt, args...)
	if err != nil {
		return false, err
	}
	return len(items) > 0, nil
}

// ExistsCtx implements Completer.
func (p *partialQuery) ExistsCtx(ctx context.Context) (bool, error) {
	return p.execExists(ctx, false, nil)
}

// TxExistsCtx implements Completer.
func (p *partialQuery) TxExistsCtx(ctx context.Context, tx *sql.Tx) (bool, error) {
	return p.execExists(ctx, true, tx)
}

// Exists implements Completer.
func (p *partialQuery) Exists() (bool, error) {
	return p.execExists(context.Background(), false, nil)
}

// find where in list implements Completer.
func (p *partialQuery) In(field string, values []interface{}) Completer {
	if p.err != nil {
		return p
	}
	if len(values) == 0 {
		p.conditions = append(p.conditions, sqlClause{rawSQL: "1=0"})
		return p
	}

	argsCopy := make([]interface{}, len(values))
	copy(argsCopy, values)
	p.conditions = append(p.conditions, sqlClause{inField: field, inValues: argsCopy})
	return p
}

// update table
func (q Query) Update(i interface{}) Completer {
	m, _, name, err := utility.ToMap(i)
	if err != nil {
		return &partialQuery{err: err, query: q}
	}
	return &partialQuery{kind: kindUpdate, table: name, query: q, data: m}
}

// delete data
func (q Query) Delete(i interface{}) Completer {
	m, _, name, err := utility.ToMap(i)
	if err != nil {
		return &partialQuery{err: err, query: q}
	}
	return &partialQuery{kind: kindDelete, table: name, query: q, data: m}
}

func (q Query) execFindAll(ctx context.Context, useTx bool, tx *sql.Tx, i interface{}) ([]map[string]interface{}, error) {
	if err := q.checkConn(useTx, tx); err != nil {
		return nil, err
	}
	m, _, name, err := utility.ToMap(i)
	if err != nil {
		return nil, err
	}
	if err := q.validateIdentifier(name); err != nil {
		return nil, fmt.Errorf("invalid table name: %w", err)
	}
	p := &partialQuery{kind: kindSelect, table: name, query: q, data: m}
	return p.fetchData(ctx, useTx, tx, fmt.Sprintf("SELECT * FROM %s;", name))
}

// find all from relation
func (q Query) FindAll(i interface{}) ([]map[string]interface{}, error) {
	return q.execFindAll(context.Background(), false, nil, i)
}

// find all with context from relation
func (q Query) FindAllCtx(ctx context.Context, i interface{}) ([]map[string]interface{}, error) {
	return q.execFindAll(ctx, false, nil, i)
}

// TX find all with context from relation
func (q Query) TxFindAllCtx(ctx context.Context, tx *sql.Tx, i interface{}) ([]map[string]interface{}, error) {
	return q.execFindAll(ctx, true, tx, i)
}

// find all from relation
func (p *partialQuery) fetchData(ctx context.Context, useTx bool, tx *sql.Tx, stmt string, queryArgs ...interface{}) ([]map[string]interface{}, error) {
	if err := p.query.checkConn(useTx, tx); err != nil {
		return nil, err
	}

	var rows *sql.Rows
	var err error
	if useTx {
		rows, err = tx.QueryContext(ctx, stmt, queryArgs...)
	} else {
		rows, err = p.query.Conn.QueryContext(ctx, stmt, queryArgs...)
	}

	p.query.logQuery(stmt, queryArgs, err)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	colCount := len(columns)

	values := make([]interface{}, colCount)
	scanArgs := make([]interface{}, colCount)

	for i := range values {
		scanArgs[i] = &values[i]
	}

	items := make([]map[string]interface{}, 0)
	for rows.Next() {
		if err := rows.Scan(scanArgs...); err != nil {
			return nil, err
		}
		res := make(map[string]interface{}, colCount)
		for i, column := range columns {
			res[column] = values[i]
		}
		items = append(items, res)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return items, nil
}

// find data from relation
func (q Query) Find(i interface{}) Completer {
	m, _, name, err := utility.ToMap(i)
	if err != nil {
		return &partialQuery{err: err, query: q}
	}
	return &partialQuery{kind: kindSelect, table: name, query: q, data: m}
}

// Select implements Completer.
func (p *partialQuery) Select(columns ...string) Completer {
	if p.err != nil {
		return p
	}
	p.columns = append(p.columns, columns...)
	return p
}

// Skip implements Completer.
func (p *partialQuery) Skip(offset int64) Completer {
	if p.err != nil {
		return p
	}
	p.hasOffset = true
	p.offset = offset
	return p
}

// Take implements Completer.
func (p *partialQuery) Take(limit int64) Completer {
	if p.err != nil {
		return p
	}
	p.hasLimit = true
	p.limit = limit
	return p
}
