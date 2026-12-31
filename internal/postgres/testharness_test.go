package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// schemaDir is the goose migrations directory, relative to this package
// (go test sets the working directory to the package under test).
const schemaDir = "../../sql/schema"

var testPool *pgxpool.Pool

// TestMain starts a single postgres:16 container for the whole package,
// applies the goose migrations once, and hands out a shared *pgxpool.Pool.
// Individual tests call resetDB(t) between runs instead of paying for a
// fresh container each time.
func TestMain(m *testing.M) {
	ctx := context.Background()

	dsn, terminate, err := startPostgresContainer(ctx)
	if err != nil {
		log.Fatalf("failed to start postgres container: %v", err)
	}
	defer terminate()

	if err := runMigrations(dsn, migrateUp); err != nil {
		log.Fatalf("failed to run migrations: %v", err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		log.Fatalf("failed to create pgx pool: %v", err)
	}
	defer pool.Close()
	testPool = pool

	os.Exit(m.Run())
}

// newTestPool returns the package-wide pgxpool.Pool connected to the
// shared, already-migrated test container.
func newTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testPool == nil {
		t.Fatal("test pool not initialized — is TestMain running?")
	}
	return testPool
}

// newTestStore builds a Store on top of the shared test pool, for tests that
// exercise the postgres.Store methods directly.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	return New(newTestPool(t))
}

// resetDB truncates every table so each test starts from a clean slate,
// mirroring the integration suite's resetDB (tests/setup_test.go).
func resetDB(t *testing.T) {
	t.Helper()

	ctx := context.Background()
	const stmt = `TRUNCATE users, titles, ratings, rating_seasons, comments,
		comment_seasons, groups, group_members, group_titles,
		group_title_seasons, activity_events, activity_event_reads, activity_read_floors,
		group_invites, invite_sends, invite_optouts
		RESTART IDENTITY CASCADE`

	if _, err := newTestPool(t).Exec(ctx, stmt); err != nil {
		t.Fatalf("failed to reset db: %v", err)
	}
}

// startPostgresContainer spins up a fresh postgres:16 container and returns
// its DSN plus a cleanup function that terminates it.
func startPostgresContainer(ctx context.Context) (dsn string, terminate func(), err error) {
	pgContainer, err := postgres.Run(ctx,
		"postgres:16",
		postgres.WithDatabase("testdb"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		return "", nil, fmt.Errorf("run postgres container: %w", err)
	}

	dsn, err = pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = pgContainer.Terminate(ctx)
		return "", nil, fmt.Errorf("get connection string: %w", err)
	}

	terminate = func() {
		tctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = pgContainer.Terminate(tctx)
	}

	return dsn, terminate, nil
}

type migrateDirection string

const (
	migrateUp   migrateDirection = "up"
	migrateDown migrateDirection = "down"
)

// runMigrations opens its own *sql.DB (via the pgx stdlib driver) against
// dsn and runs the goose migrations in schemaDir in the given direction.
func runMigrations(dsn string, direction migrateDirection) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open sql.DB: %w", err)
	}
	defer db.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}

	switch direction {
	case migrateUp:
		return goose.Up(db, schemaDir)
	case migrateDown:
		return goose.Down(db, schemaDir)
	default:
		return fmt.Errorf("unknown migration direction %q", direction)
	}
}

// tableNames lists every relation the migrations leave behind, used to assert
// the schema is fully applied after "goose up". Views count: information_schema
// .tables lists them alongside tables, and activity_visible_events is schema the
// activity queries depend on exactly as much as a table.
var tableNames = []string{
	"users", "titles", "ratings", "rating_seasons",
	"comments", "comment_seasons", "groups", "group_members",
	"group_titles", "group_title_seasons",
	"activity_events", "activity_event_reads", "activity_read_floors", "activity_visible_events",
	"group_invites", "invite_sends", "invite_optouts",
}

// existingTables returns which of tableNames are currently present in the
// public schema. goose's own bookkeeping table (goose_db_version) is
// excluded — it isn't part of 001_init.sql's schema.
func existingTables(t *testing.T, db *sql.DB) []string {
	t.Helper()

	rows, err := db.Query(`SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name <> 'goose_db_version'`)
	if err != nil {
		t.Fatalf("failed to query information_schema.tables: %v", err)
	}
	defer rows.Close()

	var found []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("failed to scan table name: %v", err)
		}
		found = append(found, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows error: %v", err)
	}
	return found
}

// TestMigrationsUpDown runs goose up -> down -> up against a fresh
// container (independent of the package's shared one) and asserts that:
//   - each step succeeds without error, and
//   - after the final "up", all 10 tables from 001_init.sql exist.
func TestMigrationsUpDown(t *testing.T) {
	ctx := context.Background()

	dsn, terminate, err := startPostgresContainer(ctx)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}
	defer terminate()

	if err := runMigrations(dsn, migrateUp); err != nil {
		t.Fatalf("goose up failed: %v", err)
	}
	if err := runMigrations(dsn, migrateDown); err != nil {
		t.Fatalf("goose down failed: %v", err)
	}
	if err := runMigrations(dsn, migrateUp); err != nil {
		t.Fatalf("second goose up failed: %v", err)
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("failed to open sql.DB: %v", err)
	}
	defer db.Close()

	found := existingTables(t, db)
	for _, want := range tableNames {
		ok := false
		for _, got := range found {
			if got == want {
				ok = true
				break
			}
		}
		if !ok {
			t.Errorf("expected table %q to exist after migrations, found tables: %v", want, found)
		}
	}
	if len(found) != len(tableNames) {
		t.Errorf("expected exactly %d tables, found %d: %v", len(tableNames), len(found), found)
	}
}

// seedPreGroupScopedRow inserts a group (optionally soft-deleted) that holds
// titleId, optionally with userId as a member, plus — when rowId is non-empty —
// a pre-003 rating and comment by userId on titleId. The ratings/comments rows
// are written without group_id, which is exactly the shape migration 003 has to
// attribute.
func seedPreGroupScopedRow(t *testing.T, db *sql.DB, groupId, userId, titleId string, deleted, isMember bool) {
	t.Helper()

	if _, err := db.Exec(`INSERT INTO groups (id, name, owner_id, deleted) VALUES ($1, $1, $2, $3)`,
		groupId, userId, deleted); err != nil {
		t.Fatalf("failed to seed group %s: %v", groupId, err)
	}
	if isMember {
		if _, err := db.Exec(`INSERT INTO group_members (group_id, user_id) VALUES ($1, $2)`, groupId, userId); err != nil {
			t.Fatalf("failed to seed membership of %s in %s: %v", userId, groupId, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO group_titles (group_id, title_id) VALUES ($1, $2)`, groupId, titleId); err != nil {
		t.Fatalf("failed to seed group title %s in %s: %v", titleId, groupId, err)
	}
}

// seedPreGroupScopedFacts inserts one rating and one comment by userId on
// titleId, in the pre-003 shape (no group_id column to fill).
func seedPreGroupScopedFacts(t *testing.T, db *sql.DB, rowId, userId, titleId string) {
	t.Helper()

	if _, err := db.Exec(`INSERT INTO ratings (id, title_id, user_id, note) VALUES ($1, $2, $3, 7)`,
		rowId, titleId, userId); err != nil {
		t.Fatalf("failed to seed rating %s: %v", rowId, err)
	}
	if _, err := db.Exec(`INSERT INTO comments (id, title_id, user_id, comment) VALUES ($1, $2, $3, 'seeded')`,
		rowId, titleId, userId); err != nil {
		t.Fatalf("failed to seed comment %s: %v", rowId, err)
	}
}

// truncatePreGroupScoped clears everything migration 003 reads, so the next
// case starts from a clean slate on the same container.
func truncatePreGroupScoped(t *testing.T, db *sql.DB) {
	t.Helper()

	if _, err := db.Exec(`TRUNCATE ratings, rating_seasons, comments, comment_seasons,
		groups, group_members, group_titles, group_title_seasons CASCADE`); err != nil {
		t.Fatalf("failed to truncate between migration cases: %v", err)
	}
}

// TestMigration003BackfillsGroupId exercises migration 003 against seeded
// pre-003 data, which TestMigrationsUpDown cannot: run against an empty
// database, both guards see NULL and the backfill UPDATEs touch zero rows, so
// the whole block passes vacuously.
//
// All three cases share one container. The two failing cases run first: goose
// wraps the migration in a transaction, so a raise leaves the database at
// version 2 with the columns never added — which is also what makes the final
// success case proof that a failed migration stays re-runnable.
func TestMigration003BackfillsGroupId(t *testing.T) {
	ctx := context.Background()

	dsn, terminate, err := startPostgresContainer(ctx)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}
	defer terminate()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("failed to open sql.DB: %v", err)
	}
	defer db.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("failed to set goose dialect: %v", err)
	}
	if err := goose.UpTo(db, schemaDir, 2); err != nil {
		t.Fatalf("goose up to version 2 failed: %v", err)
	}

	assertStoppedAtVersion2 := func(t *testing.T) {
		t.Helper()

		version, err := goose.GetDBVersion(db)
		if err != nil {
			t.Fatalf("failed to read goose version: %v", err)
		}
		if version != 2 {
			t.Errorf("expected the failed migration to record no version, database is at %d", version)
		}

		var hasColumn bool
		if err := db.QueryRow(`SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_name = 'ratings' AND column_name = 'group_id')`).Scan(&hasColumn); err != nil {
			t.Fatalf("failed to check for ratings.group_id: %v", err)
		}
		if hasColumn {
			t.Error("expected the raise to roll back the ADD COLUMN as well, ratings.group_id still exists")
		}
	}

	t.Run("aborts when a row maps to more than one group", func(t *testing.T) {
		truncatePreGroupScoped(t, db)

		// The author is a member of both groups and both hold the title, so
		// nothing but a human decision can say which group owns the rating.
		seedPreGroupScopedRow(t, db, "g-ambiguous-a", "u1", "t1", false, true)
		seedPreGroupScopedRow(t, db, "g-ambiguous-b", "u1", "t1", false, true)
		seedPreGroupScopedFacts(t, db, "r-ambiguous", "u1", "t1")

		err := goose.Up(db, schemaDir)
		if err == nil {
			t.Fatal("expected goose up to fail rather than pick one of the two candidate groups")
		}
		for _, want := range []string{"more than one group", "user u1", "title t1"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("expected the failure to mention %q, got: %v", want, err)
			}
		}
		assertStoppedAtVersion2(t)
	})

	t.Run("aborts when a row maps to no group", func(t *testing.T) {
		truncatePreGroupScoped(t, db)

		// The group holds the title but the author is not a member — the state
		// LeaveGroup leaves behind.
		seedPreGroupScopedRow(t, db, "g-orphan", "u2", "t2", false, false)
		seedPreGroupScopedFacts(t, db, "r-orphan", "u2", "t2")

		err := goose.Up(db, schemaDir)
		if err == nil {
			t.Fatal("expected goose up to fail rather than leave an unattributable row")
		}
		for _, want := range []string{"no group", "user u2", "title t2"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("expected the failure to mention %q, got: %v", want, err)
			}
		}
		assertStoppedAtVersion2(t)
	})

	t.Run("backfills the single group that holds the title and has the author as a member", func(t *testing.T) {
		truncatePreGroupScoped(t, db)

		// Only g-owner qualifies. g-not-member holds the title but the author is
		// not in it; g-deleted has both but is soft-deleted. Either predicate
		// going missing makes the row ambiguous and aborts the migration.
		seedPreGroupScopedRow(t, db, "g-owner", "u3", "t3", false, true)
		seedPreGroupScopedRow(t, db, "g-not-member", "u3", "t3", false, false)
		seedPreGroupScopedRow(t, db, "g-deleted", "u3", "t3", true, true)
		seedPreGroupScopedFacts(t, db, "r-owned", "u3", "t3")

		if err := goose.Up(db, schemaDir); err != nil {
			t.Fatalf("goose up failed on unambiguous data: %v", err)
		}

		var ratingGroup, commentGroup string
		if err := db.QueryRow(`SELECT group_id FROM ratings WHERE id = 'r-owned'`).Scan(&ratingGroup); err != nil {
			t.Fatalf("failed to read the backfilled rating: %v", err)
		}
		if err := db.QueryRow(`SELECT group_id FROM comments WHERE id = 'r-owned'`).Scan(&commentGroup); err != nil {
			t.Fatalf("failed to read the backfilled comment: %v", err)
		}
		if ratingGroup != "g-owner" {
			t.Errorf("expected the rating to be attributed to g-owner, got %q", ratingGroup)
		}
		if commentGroup != "g-owner" {
			t.Errorf("expected the comment to be attributed to g-owner, got %q", commentGroup)
		}

		var rowCount int
		if err := db.QueryRow(`SELECT count(*) FROM ratings`).Scan(&rowCount); err != nil {
			t.Fatalf("failed to count ratings: %v", err)
		}
		if rowCount != 1 {
			t.Errorf("expected the backfill to preserve the single rating, found %d", rowCount)
		}
	})
}

// TestMigration009NumericNoteColumns exercises 009 against data seeded while
// the columns are still REAL, the same "stop before, seed, migrate the rest"
// shape TestMigration003BackfillsGroupId uses — the only way to prove a type
// migration repairs pre-existing rows is to create rows in the type it is
// migrating away from, which a database already sitting at the newest schema
// cannot do.
//
// Two things are checked, both float32-era defects 009 exists to close:
//
//   - A row inserted with a genuinely noisy value (rating_seasons.rating =
//     8.92, two decimals — the shape 006 used to have to repair after the
//     fact) must come out at exactly one decimal once the column is
//     NUMERIC(3,1), not merely "close to" it.
//   - A row inserted with note = 5.6 must be findable by `note = 5.6`.
//     Before 009 it is not: comparing a REAL column against a bare numeric
//     literal has no real-numeric operator, so Postgres promotes both sides
//     to double precision — the stored float32 widens to
//     5.599999904632568 while the literal stays a clean 5.6 — and the row is
//     silently invisible to that predicate. This is the same trap 006's own
//     comment records for its WHERE clause, generalized to any future query,
//     filter or sort that compares a note. NUMERIC(3,1) removes it because
//     both sides of the comparison are then the same exact type.
func TestMigration009NumericNoteColumns(t *testing.T) {
	ctx := context.Background()

	dsn, terminate, err := startPostgresContainer(ctx)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}
	defer terminate()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("failed to open sql.DB: %v", err)
	}
	defer db.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("failed to set goose dialect: %v", err)
	}
	// 008 is the migration immediately before 009: the schema here still has
	// ratings.note and rating_seasons.rating as REAL.
	if err := goose.UpTo(db, schemaDir, 8); err != nil {
		t.Fatalf("goose up to version 8 failed: %v", err)
	}

	if _, err := db.Exec(`INSERT INTO groups (id, name, owner_id) VALUES ('g-009', 'g-009', 'u-009')`); err != nil {
		t.Fatalf("failed to seed group: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO ratings (id, title_id, user_id, group_id, note)
		VALUES ('r-clean', 't1', 'u-009', 'g-009', 5.6)`); err != nil {
		t.Fatalf("failed to seed the clean rating: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO ratings (id, title_id, user_id, group_id, note)
		VALUES ('r-dirty', 't2', 'u-009', 'g-009', 6.75)`); err != nil {
		t.Fatalf("failed to seed the dirty rating: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO rating_seasons (rating_id, season, rating)
		VALUES ('r-dirty', '1', 8.92)`); err != nil {
		t.Fatalf("failed to seed the dirty season rating: %v", err)
	}

	var preCount int
	if err := db.QueryRow(`SELECT count(*) FROM ratings WHERE note = 5.6`).Scan(&preCount); err != nil {
		t.Fatalf("failed to run the equality query before migrating: %v", err)
	}
	if preCount != 0 {
		t.Fatalf("expected `note = 5.6` to match nothing against a REAL column (the double-precision promotion trap), matched %d", preCount)
	}

	if err := goose.Up(db, schemaDir); err != nil {
		t.Fatalf("goose up (applying 009 and beyond) failed: %v", err)
	}

	var postCount int
	if err := db.QueryRow(`SELECT count(*) FROM ratings WHERE note = 5.6`).Scan(&postCount); err != nil {
		t.Fatalf("failed to run the equality query after migrating: %v", err)
	}
	if postCount != 1 {
		t.Errorf("expected `note = 5.6` to match the seeded row once note is NUMERIC(3,1), matched %d", postCount)
	}

	var cleanNote, dirtyNote, dirtySeasonRating float64
	if err := db.QueryRow(`SELECT note FROM ratings WHERE id = 'r-clean'`).Scan(&cleanNote); err != nil {
		t.Fatalf("failed to read r-clean's note: %v", err)
	}
	if cleanNote != 5.6 {
		t.Errorf("expected r-clean's note to survive as exactly 5.6, got %v", cleanNote)
	}

	if err := db.QueryRow(`SELECT note FROM ratings WHERE id = 'r-dirty'`).Scan(&dirtyNote); err != nil {
		t.Fatalf("failed to read r-dirty's note: %v", err)
	}
	if dirtyNote != 6.8 {
		t.Errorf("expected r-dirty's note (seeded noisy at 6.75) to be rounded to exactly 6.8, got %v", dirtyNote)
	}

	if err := db.QueryRow(`SELECT rating FROM rating_seasons WHERE rating_id = 'r-dirty' AND season = '1'`).Scan(&dirtySeasonRating); err != nil {
		t.Fatalf("failed to read the dirty season rating: %v", err)
	}
	if dirtySeasonRating != 8.9 {
		t.Errorf("expected the dirty season rating (seeded noisy at 8.92) to be rounded to exactly 8.9, got %v", dirtySeasonRating)
	}
}

// TestMigration016OneAccountPerEmail checks that 016 refuses to run while two
// accounts share an address in different letter case (touching neither), and
// that once it has run the database itself refuses such a second account.
func TestMigration016OneAccountPerEmail(t *testing.T) {
	ctx := context.Background()

	dsn, terminate, err := startPostgresContainer(ctx)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}
	defer terminate()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("failed to open sql.DB: %v", err)
	}
	defer db.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("failed to set goose dialect: %v", err)
	}
	if err := goose.UpTo(db, schemaDir, 15); err != nil {
		t.Fatalf("goose up to version 15 failed: %v", err)
	}

	addUser := func(id, email string) error {
		_, err := db.Exec(`INSERT INTO users (id, username, email) VALUES ($1, $1, $2)`, id, email)
		return err
	}
	countUsers := func(t *testing.T) int {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM users`).Scan(&n); err != nil {
			t.Fatalf("failed to count users: %v", err)
		}
		return n
	}

	t.Run("stops, and removes nothing, while an address belongs to two accounts", func(t *testing.T) {
		for id, email := range map[string]string{"u-upper": "Ana@Example.com", "u-lower": "ana@example.com", "u-other": "bia@example.com"} {
			if err := addUser(id, email); err != nil {
				t.Fatalf("failed to seed %s: %v", id, err)
			}
		}

		err := goose.Up(db, schemaDir)
		if err == nil {
			t.Fatal("expected goose up to fail rather than choose between two accounts")
		}
		for _, want := range []string{"1 address(es)", "Nothing was changed"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("expected the failure to mention %q, got: %v", want, err)
			}
		}
		if strings.Contains(strings.ToLower(err.Error()), "ana@example.com") {
			t.Errorf("the failure must not carry anyone's address, got: %v", err)
		}
		version, verr := goose.GetDBVersion(db)
		if verr != nil {
			t.Fatalf("failed to read goose version: %v", verr)
		}
		if version != 15 {
			t.Errorf("expected the database to stay at version 15, it is at %d", version)
		}
		if got := countUsers(t); got != 3 {
			t.Errorf("expected all 3 accounts to remain, found %d", got)
		}
	})

	t.Run("runs once a person has settled the pair, and then refuses a second account for an address", func(t *testing.T) {
		if _, err := db.Exec(`UPDATE users SET email = '' WHERE id = 'u-upper'`); err != nil {
			t.Fatalf("failed to settle the pair: %v", err)
		}
		if err := goose.Up(db, schemaDir); err != nil {
			t.Fatalf("goose up failed after the pair was settled: %v", err)
		}

		if err := addUser("u-again", "ANA@example.COM"); !isUniqueViolation(err) {
			t.Errorf("expected a unique violation for the same address in another case, got: %v", err)
		}
		if err := addUser("u-new", "caio@example.com"); err != nil {
			t.Errorf("a new address must still be accepted, got: %v", err)
		}
		// Accounts without an address (older rows) do not collide with each other.
		if err := addUser("u-empty", ""); err != nil {
			t.Errorf("a second account without an address must still be accepted, got: %v", err)
		}
	})
}
