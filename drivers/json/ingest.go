package json

// xmlud.go contains functionality common to the
// various JSON import mechanisms.

import (
	"bytes"
	"context"
	"database/sql"
	stdj "encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
)

type nextObject func() (map[string]any, []byte, error)

// detectObjects determines the final column kinds without retaining the
// objects. The insertion pass replays them against the complete schema.
func (jb *ingestJob) detectObjects(ctx context.Context, proc *processor, scanner func(io.Reader) nextObject) error {
	r, err := jb.newRdrFn(ctx)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseFileReader, r)
	next := scanner(r)
	for {
		if err := ctx.Err(); err != nil {
			return errz.Err(err)
		}
		obj, chunk, err := next()
		if err != nil || obj == nil {
			return err
		}
		if _, err = proc.sampleObject(obj, chunk); err != nil {
			return err
		}
		proc.markSchemaClean()
	}
}

// ingestObjects handles JSON arrays of objects and JSON Lines. Only the
// scanner differs between the two formats.
func ingestObjects(ctx context.Context, job *ingestJob, format string, scanner func(io.Reader) nextObject) error {
	log := lg.FromContext(ctx)
	defer lg.WarnIfCloseError(log, "Close JSON ingest job", job)

	dl := job.destGrip.SQLDriver().Dialect()
	if dl.CanWidenIngest {
		err := job.ingestObjectsOnePass(ctx, format, scanner)
		if !errors.Is(err, errNeedTwoPass) {
			return err
		}
		log.Debug("Column widened to text after the sample: ingesting again with the final column kinds")
	}

	proc := newProcessor(job.flatten, dl.IngestDecimal)
	if err := job.detectObjects(ctx, proc, scanner); err != nil {
		return err
	}
	r, err := job.newRdrFn(ctx)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r)
	pool, err := job.destGrip.DB(ctx)
	if err != nil {
		return err
	}
	bar := progress.FromContext(ctx).NewUnitCounter("Ingest "+format, "object")
	defer bar.Stop()
	return job.insertObjectsBatch(ctx, proc, pool, scanner(r), format, bar)
}

// errNeedTwoPass is returned by ingestJob.ingestObjectsOnePass when a column
// must widen to text after objects have been inserted. Those objects' values
// were converted for the column's old kind, so that "0001" may have become 1,
// and widening the column can't restore them.
var errNeedTwoPass = errors.New("json ingest: column widened to text after the sample")

// ingestObjectsOnePass is for a database, such as SQLite, whose table can
// change as objects are read. It inserts one object at a time. If it returns
// errNeedTwoPass, its writes have been rolled back, and the input must be
// ingested again after all of it has been sampled.
func (jb *ingestJob) ingestObjectsOnePass(ctx context.Context, format string,
	scanner func(io.Reader) nextObject,
) error {
	log := lg.FromContext(ctx)
	bar := progress.FromContext(ctx).NewUnitCounter("Ingest "+format, "object")
	defer bar.Stop()

	drvr := jb.destGrip.SQLDriver()
	dl := drvr.Dialect()
	proc := newProcessor(jb.flatten, dl.IngestDecimal)
	r, err := jb.newRdrFn(ctx)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r)
	pool, err := jb.destGrip.DB(ctx)
	if err != nil {
		return err
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		return errz.Err(err)
	}
	defer lg.WarnIfCloseError(log, lgm.CloseDB, conn)

	// One transaction per ingest avoids a per-row fsync (gh866).
	var db sqlz.DB = conn
	var tx *sql.Tx
	if dl.TxSupport == dialect.TxFull {
		// The tx is begun with a non-cancelable ctx, so the deferred rollback
		// below is the only thing that ends it. With a cancelable ctx,
		// database/sql's own Tx.awaitDone goroutine also rolls back the tx
		// when ctx is canceled, racing our rollback. When it wins, our
		// tx.Rollback returns ErrTxDone at once, and we return while that
		// goroutine still holds (and then closes) the connection. The caller
		// may then close the cache DB and delete its file, which on Windows
		// fails while the file is still open (gh1689, see also gh1463).
		//
		// Cancellation is still honored: the conn is acquired with ctx, the
		// loop below checks ctx, the inserts execute with ctx, and ctx is
		// checked again before committing.
		tx, err = conn.BeginTx(context.WithoutCancel(ctx), nil)
		if err != nil {
			return errz.Err(err)
		}
		defer func() {
			if tx != nil {
				lg.WarnIfError(log, "Rollback JSON ingest tx", errz.Err(tx.Rollback()))
			}
		}()
		db = tx
	}

	next := scanner(r)
	var modified bool
	for count := 0; ; count++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errz.Err(ctxErr)
		}
		obj, chunk, scanErr := next()
		if scanErr != nil {
			return scanErr
		}

		// Flush a complete sample before processing the next object.
		if modified && (obj == nil || count >= jb.sampleSize) {
			// Without a tx, there's no way to undo the inserts.
			if err = jb.flushSchemaFlat(ctx, drvr, db, proc, tx != nil); err != nil {
				return err
			}
		}
		if obj == nil {
			if proc.curSchema == nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return errz.Err(ctxErr)
				}
				// There were no objects, or none had a field to store.
				return errz.Errorf("empty %s input", format)
			}
			break
		}
		bar.Incr(1)
		modified, err = proc.processObject(obj, chunk)
		if err != nil {
			return err
		}
		if proc.curSchema != nil && !modified {
			if err = jb.insertPendingFlat(ctx, drvr, db, proc); err != nil {
				return err
			}
		}
	}
	if tx != nil {
		// The tx ctx can't be canceled (see above), so tx.Commit won't refuse
		// on ctx's behalf. Check ctx here so that a cancel that arrived while
		// the final rows were written still rolls back, via the deferred
		// rollback.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errz.Err(ctxErr)
		}
		err = tx.Commit()
		tx = nil
		return errz.Err(err)
	}
	return nil
}

// insertObjectsBatch creates the table from the fixed schema that
// detectObjects determined, and writes the objects through the driver's batch
// inserter. That's much faster than an INSERT per object, particularly for
// DuckDB (gh2230). ClickHouse needs it too: it buffers prepared inserts until a
// commit, even though its transactions cannot roll back. Its batch inserter
// sends each batch explicitly and reports partial writes.
func (jb *ingestJob) insertObjectsBatch(ctx context.Context, proc *processor, db sqlz.DB,
	next nextObject, format string, bar progress.Bar,
) error {
	sch, err := proc.buildSchemaFlat()
	if err != nil {
		return err
	}
	tbl := sch.tblDefs[0]
	if len(tbl.Cols) == 0 {
		return errz.Errorf("empty %s input", format)
	}
	proc.curSchema = sch
	if err = jb.destGrip.SQLDriver().CreateTable(ctx, db, tbl); err != nil {
		return err
	}
	fns := make([]kind.MungeFunc, len(tbl.Cols))
	for i, col := range tbl.Cols {
		fns[i] = sch.colMungeFns[col]
	}
	w := libsq.NewIngestWriter(libsq.MsgIngestRecords, jb.destGrip, tbl, libsq.IngestOptions{MungeFuncs: fns})
	read := func(ctx context.Context, send func(record.Record) error) error {
		for {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return errz.Err(ctxErr)
			}
			obj, chunk, scanErr := next()
			if scanErr != nil || obj == nil {
				return scanErr
			}
			fields, processErr := proc.sampleObject(obj, chunk)
			if processErr != nil {
				return processErr
			}
			if len(proc.schemaDirtyEntities) > 0 {
				return errz.Errorf("%s schema changed between detection and insertion", format)
			}
			vals, flatErr := fields.flatten()
			if flatErr != nil {
				return flatErr
			}
			rec := make(record.Record, len(tbl.Cols))
			for i, col := range tbl.Cols {
				rec[i] = vals[col.Name]
			}
			if sendErr := send(rec); sendErr != nil {
				return sendErr
			}
			bar.Incr(1)
		}
	}
	_, err = libsq.WriteIngestRecords(ctx, w, tbl, nil, read)
	return err
}

// ingestJob describes a single ingest job, where the JSON
// at fromSrc is read via newRdrFn and the resulting records
// are written to destGrip.
type ingestJob struct {
	destGrip driver.Grip

	fromSrc  *source.Source
	newRdrFn files.NewReaderFunc

	// stmtCache holds the prepared insert statements, keyed by table name
	// and then by insertion.stmtKey. A statement carries the column kinds
	// of its table at the time it was prepared, so the statements for a
	// table are dropped when the table's schema changes.
	stmtCache map[string]map[string]*driver.StmtExecer

	// sampleSize is the maximum number of values to
	// sample to determine the kind of an element.
	sampleSize int

	// flatten specifies that the fields of nested JSON objects are
	// imported as fields of the single top-level table, with a
	// scoped column name.
	//
	// TODO: flatten should come from src.Options
	flatten bool
}

// Close closes the ingestJob. In particular, it closes any cached statements.
func (jb *ingestJob) Close() error {
	var err error
	for tbl := range jb.stmtCache {
		err = errz.Append(err, jb.dropCachedStmts(tbl))
	}
	return err
}

// dropCachedStmts closes and removes the cached insert statements for tbl.
// It must be called before the schema of tbl changes, because a cached
// statement munges values for the column kinds it was prepared with.
func (jb *ingestJob) dropCachedStmts(tbl string) error {
	var err error
	for _, stmt := range jb.stmtCache[tbl] {
		err = errz.Append(err, stmt.Close())
	}
	delete(jb.stmtCache, tbl)
	return err
}

// execInsertions performs db INSERT for each of the insertions.
// The caller must ensure that ingestJob.Close is eventually called.
func (jb *ingestJob) execInsertions(ctx context.Context, drvr driver.SQLDriver,
	db sqlz.DB, insertions []*insertion,
) error {
	// TODO: Although we cache the insert statements (driver.StmtExecer), this
	// is still pretty inefficient. We should be able to use driver.BatchInsert.
	// But that requires interaction with execSchemaDelta, so that we
	// can create a new BatchInsert instance if the schema changes.
	// And execSchemaDelta is not yet fully implemented.

	var (
		execer *driver.StmtExecer
		ok     bool
		err    error
	)

	for _, insert := range insertions {
		if execer, ok = jb.stmtCache[insert.tbl][insert.stmtKey]; !ok {
			if execer, err = drvr.PrepareInsertStmt(ctx, db, insert.tbl, insert.cols, 1); err != nil {
				return err
			}

			// Note that we don't close the execer here, because we cache it.
			// It will be closed via ingestJob.Close, or via
			// ingestJob.dropCachedStmts if the table's schema changes.
			if jb.stmtCache[insert.tbl] == nil {
				jb.stmtCache[insert.tbl] = map[string]*driver.StmtExecer{}
			}
			jb.stmtCache[insert.tbl][insert.stmtKey] = execer
		}

		if err = execer.Munge(insert.vals); err != nil {
			return err
		}

		if _, err = execer.Exec(ctx, insert.vals...); err != nil {
			return err
		}
	}

	return nil
}

type ingestFunc func(ctx context.Context, job *ingestJob) error

var (
	_ ingestFunc = ingestJSON
	_ ingestFunc = ingestJSONA
	_ ingestFunc = ingestJSONL
)

const (
	leftBrace    = stdj.Delim('{')
	rightBrace   = stdj.Delim('}')
	leftBracket  = stdj.Delim('[')
	rightBracket = stdj.Delim(']')

	// colScopeSep is used when generating flat column names. Thus
	// an entity "name.first" becomes "name_first".
	colScopeSep = "_"
)

// objectValueSet is the set of values for each of the fields of
// a top-level JSON object. It is a map of entity to a map
// of fieldName:fieldValue. For a nested JSON object, the value set
// may refer to several entities, and thus may decompose into
// insertions to several tables.
type objectValueSet map[*entity]map[string]any

// processor process JSON objects.
type processor struct {
	root      *entity
	curSchema *ingestSchema

	// schemaDirtyEntities tracks entities whose structure have been modified.
	schemaDirtyEntities map[*entity]struct{}

	curObjVals objectValueSet

	colNamesOrdered []string

	unwrittenObjVals []objectValueSet

	// leadingEmpties is the count of unwritten objects, before those in
	// unwrittenObjVals, that have no fields to store. They can't be written
	// until another object has a field, and thus there's a table. There's no
	// limit on how many there are, so they're counted instead of held.
	leadingEmpties int

	decimals kind.DecimalRange
	// if flattened is true, the JSON object will be flattened into a single table.
	flatten bool
}

func newProcessor(flatten bool, decimals kind.DecimalRange) *processor {
	return &processor{
		decimals:  decimals,
		flatten:   flatten,
		curSchema: nil,
		root: &entity{
			name:      source.MonotableName,
			detectors: map[string]*kind.Detector{},
			kinds:     map[string]kind.Kind{},
		},
		schemaDirtyEntities: map[*entity]struct{}{},
	}
}

func (p *processor) markSchemaDirty(e *entity) {
	p.schemaDirtyEntities[e] = struct{}{}
}

func (p *processor) markSchemaClean() {
	for k := range p.schemaDirtyEntities {
		delete(p.schemaDirtyEntities, k)
	}
}

// calcColName calculates the appropriate DB column name from
// a field. The result is different if p.flatten is true (in which
// case the column name may have a prefix derived from the entity's
// parent).
func (p *processor) calcColName(ent *entity, fieldName string) string {
	if !p.flatten {
		return fieldName
	}

	// Otherwise we namespace the column name.
	if ent.parent == nil {
		return fieldName
	}

	colName := ent.name + colScopeSep + fieldName
	return p.calcColName(ent.parent, colName)
}

// buildSchemaFlat currently only builds a flat (single table) schema.
func (p *processor) buildSchemaFlat() (*ingestSchema, error) {
	tblDef := &schema.Table{
		Name: source.MonotableName,
	}

	var colDefs []*schema.Column

	schma := &ingestSchema{
		colMungeFns: map[*schema.Column]kind.MungeFunc{},
		entityTbls:  map[*entity]*schema.Table{},
		tblDefs:     []*schema.Table{tblDef}, // Single table only because flat
	}

	visitFn := func(e *entity) error {
		schma.entityTbls[e] = tblDef

		for _, field := range e.fieldNames {
			if detector, ok := e.detectors[field]; ok {
				// If it has a detector, it's a regular field
				k, mungeFn, err := detector.Detect()
				if err != nil {
					return errz.Err(err)
				}

				colName := p.calcColName(e, field)
				colDef := &schema.Column{
					Name:  colName,
					Table: tblDef,
					Kind:  kind.IngestKind(k),
				}

				colDefs = append(colDefs, colDef)
				if mungeFn != nil {
					schma.colMungeFns[colDef] = mungeFn
				}
				continue
			}
		}

		return nil
	}

	err := walkEntity(p.root, visitFn)
	if err != nil {
		return nil, err
	}

	// Add the column names, in the correct order
	for _, colName := range p.colNamesOrdered {
		for j := range colDefs {
			if colDefs[j].Name == colName {
				tblDef.Cols = append(tblDef.Cols, colDefs[j])
			}
		}
	}

	return schma, nil
}

// processObject queues a row for insertion after any schema changes.
func (p *processor) processObject(m map[string]any, chunk []byte) (dirtySchema bool, err error) {
	vals, err := p.sampleObject(m, chunk)
	switch {
	case err != nil:
	case p.curSchema == nil && len(p.unwrittenObjVals) == 0 && len(vals) == 0:
		p.leadingEmpties++
	default:
		p.unwrittenObjVals = append(p.unwrittenObjVals, vals)
	}
	return len(p.schemaDirtyEntities) > 0, err
}

// sampleObject updates the column detectors without queuing the row.
// Two-pass ingest can discard it during detection and send it directly
// to the batch writer on replay.
func (p *processor) sampleObject(m map[string]any, chunk []byte) (objectValueSet, error) {
	vals := make(objectValueSet)
	p.curObjVals = vals
	err := p.doAddObject(p.root, m)
	p.curObjVals = nil
	if err != nil {
		return nil, err
	}
	if len(p.schemaDirtyEntities) > 0 {
		if err = p.updateColNames(chunk); err != nil {
			return nil, err
		}
	}
	return vals, nil
}

func (p *processor) updateColNames(chunk []byte) error {
	colNames, err := columnOrderFlat(chunk)
	if err != nil {
		return err
	}

	for _, colName := range colNames {
		if !stringz.InSlice(p.colNamesOrdered, colName) {
			p.colNamesOrdered = append(p.colNamesOrdered, colName)
		}
	}

	return nil
}

// hasNoFields returns true if val is an empty array, or an object that holds
// nothing but such values.
func hasNoFields(val any) bool {
	switch val := val.(type) {
	case []any:
		return len(val) == 0
	case map[string]any:
		for _, v := range val {
			if !hasNoFields(v) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (p *processor) doAddObject(ent *entity, m map[string]any) error {
	var err error

	for fieldName, val := range m {
		if hasNoFields(val) {
			// There's nothing to store. Don't record the field as nested, because
			// it can still have a regular value in a later object.
			continue
		}

		switch val := val.(type) {
		case map[string]any:
			// time to recurse
			child := ent.getChild(fieldName)
			if child == nil {
				p.markSchemaDirty(ent)

				if !stringz.InSlice(ent.fieldNames, fieldName) {
					// The field name could already exist (even without
					// the child existing) if we encountered
					// the field before but it was nil
					ent.fieldNames = append(ent.fieldNames, fieldName)
				}

				child = &entity{
					name:      fieldName,
					parent:    ent,
					detectors: map[string]*kind.Detector{},
					kinds:     map[string]kind.Kind{},
				}
				ent.children = append(ent.children, child)
			} else if child.isArray {
				// Child already exists
				// Safety check
				return errz.Errorf("JSON entity {%s} previously detected as array, but now detected as object",
					ent.String())
			}

			if err = p.doAddObject(child, val); err != nil {
				return err
			}

		case []any:
			if !stringz.InSlice(ent.fieldNames, fieldName) {
				ent.fieldNames = append(ent.fieldNames, fieldName)
			}
		default:
			// It's a regular value
			detector, ok := ent.detectors[fieldName]
			if !ok {
				p.markSchemaDirty(ent)
				if stringz.InSlice(ent.fieldNames, fieldName) {
					return errz.Errorf("JSON field {%s} was previously detected as a nested field (object or array)",
						fieldName)
				}

				ent.fieldNames = append(ent.fieldNames, fieldName)

				detector = kind.NewDetectorWithDecimal(p.decimals)
				ent.detectors[fieldName] = detector
			}

			entVals := p.curObjVals[ent]
			if entVals == nil {
				entVals = map[string]any{}
				p.curObjVals[ent] = entVals
			}

			colName := p.calcColName(ent, fieldName)
			entVals[colName] = val

			// A round float such as 1.0 is sampled as an int, both before and
			// after the column is defined, so that a column doesn't change
			// kind depending on where in the input such a value appears.
			sampleVal := maybeFloatToInt(val)

			colDef := p.getColDef(ent, colName)
			if colDef == nil {
				if sampleVal != nil {
					detector.Sample(sampleVal)
				}
				continue
			}

			// REVISIT: We don't need to hold onto the samples after we've detected
			// the kind, it's just holding onto memory. We should probably nil out
			// the detector.

			// The column is already defined. Check if the value is allowed.
			if !p.fieldValAllowed(detector, colDef, sampleVal) {
				p.markSchemaDirty(ent)
			}
		}
	}

	return nil
}

// fieldValAllowed samples val with detector, and returns true if the column
// col keeps its kind. A Text column is sampled too, since it may
// have been created from a sample of only nulls, which decides nothing.
//
// When col keeps its kind and matches detector's detected kind, col's entry in
// p.curSchema.colMungeFns is updated from detector, so that a narrowed time
// layout or newly acquired munge func (such as a bool column seeing its first
// string value) is applied to val and subsequent rows.
func (p *processor) fieldValAllowed(detector *kind.Detector, col *schema.Column, val any) bool {
	if val == nil || col == nil {
		return true
	}

	detector.Sample(val)
	k, mungeFn, err := detector.Detect()
	if err != nil {
		return false
	}

	if kind.IngestKind(k) != col.Kind {
		return false
	}

	if k == col.Kind && p.curSchema != nil {
		if mungeFn != nil {
			p.curSchema.colMungeFns[col] = mungeFn
		} else {
			delete(p.curSchema.colMungeFns, col)
		}
	}

	return true
}

// getColDef returns the schema.Column, or nil if not existing.
func (p *processor) getColDef(ent *entity, colName string) *schema.Column {
	if p == nil || p.curSchema == nil || p.curSchema.entityTbls == nil {
		return nil
	}

	tblDef, ok := p.curSchema.entityTbls[ent]
	if !ok || tblDef == nil {
		return nil
	}

	colDef, err := tblDef.FindCol(colName)
	if err != nil {
		return nil
	}

	return colDef
}

// flatten collects the namespaced values of one object into a single row.
func (v objectValueSet) flatten() (map[string]any, error) {
	vals := map[string]any{}
	for ent, fields := range v {
		for name, val := range fields {
			if _, ok := vals[name]; ok {
				return nil, errz.Errorf("column {%s} already exists, but found column with same name in {%s}", name, ent)
			}
			vals[name] = val
		}
	}
	return vals, nil
}

// buildInsertionsFlat builds a set of DB insertions from the
// processor's unwrittenObjVals. After a non-error return, unwrittenObjVals
// is empty.
func (p *processor) buildInsertionsFlat(schma *ingestSchema) ([]*insertion, error) {
	if len(schma.tblDefs) != 1 {
		return nil, errz.Errorf("expected 1 table for flat JSON processing but got %d", len(schma.tblDefs))
	}

	tblDef := schma.tblDefs[0]
	var insertions []*insertion

	// Each of unwrittenObjVals is effectively an INSERT row
	for _, objValSet := range p.unwrittenObjVals {
		colVals, flatErr := objValSet.flatten()
		if flatErr != nil {
			return nil, flatErr
		}
		colNames := make([]string, 0, len(colVals))
		for name := range colVals {
			colNames = append(colNames, name)
		}
		if len(colNames) == 0 {
			insertions = append(insertions, newEmptyInsertion(tblDef))
			continue
		}
		sort.Strings(colNames)
		vals := make([]any, len(colNames))
		for i, colName := range colNames {
			val, err := mungeColVal(schma, tblDef, colName, colVals[colName])
			if err != nil {
				return nil, err
			}
			vals[i] = val
		}
		insertions = append(insertions, newInsertion(tblDef.Name, colNames, vals))
	}

	p.unwrittenObjVals = p.unwrittenObjVals[:0]

	return insertions, nil
}

// newEmptyInsertion returns an insertion for an object that has no fields to
// store, but is still a row. An INSERT needs a column, so it explicitly sets
// the first one to null.
func newEmptyInsertion(tblDef *schema.Table) *insertion {
	return newInsertion(tblDef.Name, []string{tblDef.Cols[0].Name}, []any{nil})
}

// flushSchemaFlat builds the schema from the objects proc has processed,
// applies any change to the DB, and inserts the objects not yet written. If no
// object has had a field to store, there's no table to create yet: the objects
// stay pending, and proc.curSchema stays nil. If canRestart is true, and a
// column of the existing table must widen to text, it returns errNeedTwoPass.
func (jb *ingestJob) flushSchemaFlat(ctx context.Context, drvr driver.SQLDriver, db sqlz.DB,
	proc *processor, canRestart bool,
) error {
	newSchema, err := proc.buildSchemaFlat()
	if err != nil {
		return err
	}
	if len(newSchema.tblDefs[0].Cols) == 0 {
		proc.markSchemaClean()
		return nil
	}
	if canRestart && widensToText(proc.curSchema, newSchema) {
		return errz.Err(errNeedTwoPass)
	}

	// execSchemaDelta drops the cached insert statements of each altered
	// table: they don't know that a column's kind changed.
	if err = jb.execSchemaDelta(ctx, drvr, db, proc.curSchema, newSchema); err != nil {
		return err
	}

	// The DB has been updated with the current schema, so we mark it as
	// clean.
	proc.markSchemaClean()

	// The processor needs the schema too: it checks each later value against
	// its column's kind, and dirties the schema if it doesn't fit.
	proc.curSchema = newSchema

	return jb.insertPendingFlat(ctx, drvr, db, proc)
}

// widensToText returns true if a column of curSchema, which may be nil, has
// kind.Text in newSchema but not in curSchema.
func widensToText(curSchema, newSchema *ingestSchema) bool {
	if curSchema == nil {
		return false
	}
	for _, oldCol := range curSchema.tblDefs[0].Cols {
		newCol, err := newSchema.tblDefs[0].FindCol(oldCol.Name)
		if err == nil && newCol.Kind == kind.Text && oldCol.Kind != kind.Text {
			return true
		}
	}
	return false
}

// insertPendingFlat inserts the objects proc has processed but not yet
// written.
func (jb *ingestJob) insertPendingFlat(ctx context.Context, drvr driver.SQLDriver, db sqlz.DB,
	proc *processor,
) error {
	if proc.leadingEmpties > 0 {
		empty := []*insertion{newEmptyInsertion(proc.curSchema.tblDefs[0])}
		for ; proc.leadingEmpties > 0; proc.leadingEmpties-- {
			if err := jb.execInsertions(ctx, drvr, db, empty); err != nil {
				return err
			}
		}
	}

	insertions, err := proc.buildInsertionsFlat(proc.curSchema)
	if err != nil {
		return err
	}

	return jb.execInsertions(ctx, drvr, db, insertions)
}

// mungeColVal applies the munge func (if any) that schma holds for column
// colName of tblDef to val. A JSON null (nil val) is returned as nil.
func mungeColVal(schma *ingestSchema, tblDef *schema.Table, colName string, val any) (any, error) {
	if val == nil {
		return nil, nil //nolint:nilnil
	}

	colDef, err := tblDef.FindCol(colName)
	if err != nil {
		// No column definition: leave the value alone, and let the insert
		// report the missing column.
		return val, nil //nolint:nilerr
	}

	if colDef.Kind == kind.Text {
		return kind.IngestText(val), nil
	}

	mungeFn, ok := schma.colMungeFns[colDef]
	if !ok || mungeFn == nil {
		return val, nil
	}

	val, err = mungeFn(val)
	if err != nil {
		return nil, errz.Wrapf(err, "JSON field {%s}", colName)
	}
	return val, nil
}

// entity models the structure of a JSON entity, either an object or an array.
type entity struct {
	parent *entity

	// detectors holds a kind detector for each non-entity field
	// of entity. That is, it holds a detector for each string or number
	// field etc, but not for an object or array field.
	detectors map[string]*kind.Detector

	// kinds is the sibling of detectors, holding a kind.Kind for each field,
	// once the detector has detected the kind.
	kinds map[string]kind.Kind

	name     string
	children []*entity

	// fieldName holds the names of each field. This includes simple
	// fields (such as a number or string) and nested types like
	// object or array.
	fieldNames []string

	// isArray is true if the entity is an array, false if an object.
	isArray bool
}

func (e *entity) String() string {
	name := e.name
	if name == "" {
		name = source.MonotableName
	}

	parent := e.parent
	for parent != nil {
		name = parent.String() + "." + name
		parent = parent.parent
	}

	return name
}

// fqFieldName returns the fully-qualified field name, such
// as "data.name.first_name".
func (e *entity) fqFieldName(field string) string { //nolint:unused
	return e.String() + "." + field
}

// getChild returns the named child, or nil.
func (e *entity) getChild(name string) *entity {
	for _, child := range e.children {
		if child.name == name {
			return child
		}
	}
	return nil
}

func walkEntity(ent *entity, visitFn func(*entity) error) error {
	err := visitFn(ent)
	if err != nil {
		return err
	}

	for _, child := range ent.children {
		err = walkEntity(child, visitFn)
		if err != nil {
			return err
		}
	}

	return nil
}

// ingestSchema encapsulates the table definitions that
// the JSON is ingested to.
type ingestSchema struct {
	colMungeFns map[*schema.Column]kind.MungeFunc

	// entityTbls is a mapping of entity to the table in which
	// the entity's fields will be inserted.
	entityTbls map[*entity]*schema.Table
	tblDefs    []*schema.Table
}

func (s *ingestSchema) getTable(name string) *schema.Table {
	if s == nil {
		return nil
	}

	for _, tbl := range s.tblDefs {
		if tbl.Name == name {
			return tbl
		}
	}
	return nil
}

// execSchemaDelta executes the schema delta between curSchema and newSchema.
// That is, if curSchema is nil, then newSchema is created in the DB; if
// newSchema has additional tables or columns, then those are created in the DB.
// The cached insert statements of each altered table are dropped.
func (jb *ingestJob) execSchemaDelta(ctx context.Context, drvr driver.SQLDriver, db sqlz.DB,
	curSchema, newSchema *ingestSchema,
) error {
	log := lg.FromContext(ctx)
	var err error

	if curSchema == nil {
		for _, tbl := range newSchema.tblDefs {
			err = drvr.CreateTable(ctx, db, tbl)
			if err != nil {
				return err
			}

			log.Debug("Created table", lga.Table, tbl.Name)
		}
		return nil
	}

	var alterTbls []*schema.Table
	var createTbls []*schema.Table

	for _, newTbl := range newSchema.tblDefs {
		oldTbl := curSchema.getTable(newTbl.Name)
		if oldTbl == nil {
			createTbls = append(createTbls, newTbl)
		} else if !oldTbl.Equal(newTbl) {
			alterTbls = append(alterTbls, newTbl)
		}
	}

	for _, wantTbl := range alterTbls {
		if err = jb.dropCachedStmts(wantTbl.Name); err != nil {
			return err
		}
		oldTbl := curSchema.getTable(wantTbl.Name)
		if err = execMaybeAlterTable(ctx, drvr, db, oldTbl, wantTbl); err != nil {
			return err
		}
	}

	for _, wantTbl := range createTbls {
		err = drvr.CreateTable(ctx, db, wantTbl)
		if err != nil {
			return err
		}

		log.Debug("Created table", lga.Table, wantTbl.Name)
	}

	return nil
}

func execMaybeAlterTable(ctx context.Context, drvr driver.SQLDriver, db sqlz.DB,
	oldTbl, newTbl *schema.Table,
) error {
	log := lg.FromContext(ctx)
	if newTbl == nil {
		return nil
	}
	if oldTbl == nil {
		return drvr.CreateTable(ctx, db, newTbl)
	}

	if oldTbl.Equal(newTbl) {
		return nil
	}

	tblName := newTbl.Name

	var createCols []*schema.Column
	var changes []driver.IngestColChange

	for _, newCol := range newTbl.Cols {
		oldCol, err := oldTbl.FindCol(newCol.Name)
		if err != nil {
			createCols = append(createCols, newCol)
		} else if newCol.Kind != oldCol.Kind {
			changes = append(changes, driver.IngestColChange{
				Name: newCol.Name, From: oldCol.Kind, To: newCol.Kind,
			})
		}
	}

	if len(changes) > 0 {
		if err := driver.AlterIngestColKinds(ctx, drvr, db, tblName, changes, false); err != nil {
			return err
		}
	}

	for _, col := range createCols {
		if err := drvr.AlterTableAddColumn(ctx, db, tblName, col.Name, col.Kind); err != nil {
			return err
		}
		log.Debug("Added column", lga.Table, newTbl.Name, lga.Col, col.Name)
	}

	return nil
}

// columnOrderFlat parses the json chunk and returns a slice
// containing column names, in the order they appear in chunk. An array field
// has no column, so it's left out.
// Nested fields are flattened, e.g:
//
//	{"a":1, "b": {"c":2, "d":3}}  -->  ["a", "b_c", "b_d"]
func columnOrderFlat(chunk []byte) ([]string, error) {
	dec := stdj.NewDecoder(bytes.NewReader(chunk))

	var (
		cols  []string
		stack []string
		tok   stdj.Token
		err   error
	)

	// Get the opening left-brace
	err = requireDelimToken(dec, leftBrace)
	if err != nil {
		return nil, err
	}

loop:
	for {
		// Expect tok to be a field name, or else the terminating right-brace.
		tok, err = dec.Token()
		if err != nil {
			if err == io.EOF { //nolint:errorlint
				break
			}
			return nil, errz.Err(err)
		}

		switch tok := tok.(type) {
		case string:
			// tok is a field name
			stack = append(stack, tok)

		case stdj.Delim:
			if tok == rightBrace {
				if len(stack) == 0 {
					// This is the terminating right-brace
					break loop
				}
				// Else we've come to the end of an object
				stack = stack[:len(stack)-1]
				continue
			}

		default:
			return nil, errz.Errorf("expected string field name but got %T: %s", tok, formatToken(tok))
		}

		// We've consumed the field name above, now let's see what
		// the next token is
		tok, err = dec.Token()
		if err != nil {
			return nil, errz.Err(err)
		}

		switch tok := tok.(type) {
		default:
			// This next token was a regular old value.

			// The field name is already on the stack. We generate
			// the column name...
			cols = append(cols, strings.Join(stack, colScopeSep))

			// And pop the stack.
			stack = stack[0 : len(stack)-1]

		case stdj.Delim:
			// The next token was a delimiter.

			if tok == leftBrace {
				// It's the start of a nested object.
				// Back to the top of the loop we go, so that
				// we can descend into the nested object.
				continue loop
			}

			if tok == leftBracket {
				// It's the start of an array.
				// Note that we don't descend into arrays.

				stack = stack[0 : len(stack)-1]

				err = decoderFindArrayClose(dec)
				if err != nil {
					return nil, err
				}
			}
		}
	}

	return cols, nil
}

// decoderFindArrayClose advances dec until a closing
// right-bracket ']' is located at the correct nesting level.
// The most-recently returned decoder token should have been
// the opening left-bracket '['.
func decoderFindArrayClose(dec *stdj.Decoder) error {
	var depth int
	var tok stdj.Token
	var err error

	for {
		tok, err = dec.Token()
		if err != nil {
			break
		}

		if tok == leftBracket {
			// Nested array
			depth++
			continue
		}

		if tok == rightBracket {
			if depth == 0 {
				return nil
			}
			depth--
		}
	}

	return errz.Err(err)
}

type insertion struct {
	// stmtKey identifies the insert statement for cols in ingestJob.stmtCache.
	// It's different for any two lists of columns, such as ["ab", "c"] and
	// ["a", "bc"]: sharing a statement would put values in the wrong columns.
	stmtKey string

	tbl  string
	cols []string
	vals []any
}

// newInsert should always be used to create an insertion, because
// it initializes insertion.stmtKey.
func newInsertion(tbl string, cols []string, vals []any) *insertion {
	var key []byte
	for _, col := range cols {
		key = strconv.AppendQuote(key, col)
	}
	return &insertion{
		stmtKey: string(key),
		tbl:     tbl,
		cols:    cols,
		vals:    vals,
	}
}

// cannotBeJSON returns true if the input cannot be JSON. This is a quick sanity
// check that returns true if two JSON tokens cannot be decoded from the input.
func cannotBeJSON(r io.Reader) bool {
	// Decode some JSON tokens from reader r. A minimum of two tokens are required
	// to determine if the input is JSON.
	dec := stdj.NewDecoder(r)
	if _, err := dec.Token(); err != nil {
		return true
	}

	if _, err := dec.Token(); err != nil {
		return true
	}

	return false
}

// normalizeObject is normalizeNumbers for a JSON object. It modifies m in
// place.
func normalizeObject(m map[string]any) error {
	_, err := normalizeNumbers(m)
	return err
}

// normalizeNumbers walks val, which was decoded by a json.Decoder that has
// UseNumber set. Prefer int64 so that integers beyond 2^53 stay exact.
// Keep the original spelling when a float64 would lose digits. The column
// detector can then choose an exact decimal or text, as it does for CSV.
// Numbers outside float64 range such as 1e400 still return an error.
// Objects and arrays are modified in place.
func normalizeNumbers(val any) (any, error) {
	switch val := val.(type) {
	case stdj.Number:
		if i64, err := val.Int64(); err == nil {
			return i64, nil
		}
		f64, err := val.Float64()
		if err != nil {
			return nil, errz.Wrapf(err, "json: invalid number %s", val)
		}
		if !kind.FloatPreservesNumber(val.String(), f64) {
			return val.String(), nil
		}
		return f64, nil
	case map[string]any:
		for k, v := range val {
			normalized, err := normalizeNumbers(v)
			if err != nil {
				return nil, err
			}
			val[k] = normalized
		}
		return val, nil
	case []any:
		for i, v := range val {
			normalized, err := normalizeNumbers(v)
			if err != nil {
				return nil, err
			}
			val[i] = normalized
		}
		return val, nil
	default:
		return val, nil
	}
}

// maybeFloatToInt returns an int64 if val is a float64 with a
// round integer value. If val is not a float64, it is returned
// unchanged.
//
// An integer literal that fits in an int64 is already decoded as an int64
// (see normalizeNumbers). A number written with a fraction or an exponent,
// such as 1.0 or 1e18, is decoded as a float64. We don't want that if the
// number is really an integer (especially important for id columns).
// So, if the float64 has zero after the decimal point '.' (that
// is to say, it's a round float like 1.0), we return the int64 value.
// A round float that doesn't fit in an int64 (for example 1e19) is
// returned as a float64: converting it would overflow.
func maybeFloatToInt(val any) any {
	if f64, ok := val.(float64); ok {
		floor := math.Floor(f64)
		if f64-floor == 0 && f64 > -(1<<63) && f64 < 1<<63 {
			return int64(floor)
		}
	}

	return val
}
