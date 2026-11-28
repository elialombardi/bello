package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"trello.local/backend/internal/store"
)

const testOrigin = "http://localhost:8080"

func integrationRoutes(t *testing.T, configure ...func(*API)) (*fiber.App, *gorm.DB, *redis.Client) {
	t.Helper()
	pgURL, redisURL := os.Getenv("TEST_POSTGRES_URL"), os.Getenv("TEST_REDIS_URL")
	if pgURL == "" || redisURL == "" {
		t.Skip("set TEST_POSTGRES_URL and TEST_REDIS_URL to run integration tests")
	}
	cfg := &gorm.Config{TranslateError: true, Logger: logger.Default.LogMode(logger.Silent)}
	admin, err := gorm.Open(postgres.Open(pgURL), cfg)
	if err != nil {
		t.Fatal(err)
	}
	adminPool, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adminPool.Close() })
	schema := "trello_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	})
	dsn, err := url.Parse(pgURL)
	if err != nil {
		t.Fatal(err)
	}
	params := dsn.Query()
	params.Set("search_path", schema)
	dsn.RawQuery = params.Encode()
	db, err := gorm.Open(postgres.Open(dsn.String()), cfg)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := store.Migrate(db); err != nil {
		t.Fatalf("initial migration: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("repeated migration: %v", err)
	}
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	opts.ContextTimeoutEnabled = true
	cache := redis.NewClient(opts)
	t.Cleanup(func() { _ = cache.Close() })
	if err := cache.Ping(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	a, err := New(db, cache, "integration-tests-use-their-own-secret", testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	for _, setup := range configure {
		setup(a)
	}
	app := fiber.New(fiber.Config{ErrorHandler: ErrorHandler, JSONDecoder: DecodeJSON})
	a.Register(app)
	return app, db, cache
}

func request(app *fiber.App, method, path, origin string, cookie *http.Cookie, body any) (*http.Response, error) {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return app.Test(req, fiber.TestConfig{Timeout: 6 * time.Second})
}

func expect(t *testing.T, app *fiber.App, status int, method, path string, cookie *http.Cookie, body, dst any) []*http.Cookie {
	t.Helper()
	res, err := request(app, method, path, testOrigin, cookie, body)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != status {
		payload, _ := io.ReadAll(res.Body)
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, res.StatusCode, status, payload)
	}
	if dst != nil {
		if err := json.NewDecoder(res.Body).Decode(dst); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return res.Cookies()
}

func registerUser(t *testing.T, app *fiber.App, name string) (uuid.UUID, *http.Cookie) {
	t.Helper()
	var user store.User
	cookies := expect(t, app, 201, http.MethodPost, "/api/auth/register", nil,
		fiber.Map{"username": name, "email": name + "@example.test", "password": "valid-password"}, &user)
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || user.ID == uuid.Nil {
		t.Fatalf("registration did not establish a session for %s", name)
	}
	return user.ID, cookies[0]
}

func TestAccountRoles(t *testing.T) {
	app, db, _ := integrationRoutes(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Recreate the pre-role schema inside this test's isolated database schema.
	must(db.Migrator().DropColumn(&store.User{}, "role"))
	must(db.Exec(`INSERT INTO users (username, email, password_hash) VALUES
		('existing-account', 'existing@example.test', 'unused')`).Error)
	must(store.Migrate(db))
	var existing store.User
	must(db.Take(&existing, "username = ?", "existing-account").Error)
	if existing.Role != store.RoleUser {
		t.Fatalf("migrated role = %q, want user", existing.Role)
	}
	if err := db.Model(&existing).Update("role", "owner").Error; err == nil {
		t.Fatal("database accepted an unsupported role")
	}

	adminID, admin := registerUser(t, app, "first-admin")
	targetID, target := registerUser(t, app, "target-account")
	var profile store.User
	expect(t, app, 200, "GET", "/api/auth/me", target, nil, &profile)
	if profile.Role != store.RoleUser {
		t.Fatalf("new account role = %q, want user", profile.Role)
	}
	expect(t, app, 400, "POST", "/api/auth/register", nil, fiber.Map{
		"username": "bad-role", "email": "bad-role@example.test", "password": "valid-password", "role": "administrator",
	}, nil)
	must(db.Model(&store.User{}).Where("id = ?", adminID).Update("role", store.RoleAdministrator).Error)

	path := "/api/admin/users/target-account"
	promote := fiber.Map{"role": "administrator"}
	demote := fiber.Map{"role": "user"}
	expect(t, app, 401, "GET", path, nil, nil, nil)
	expect(t, app, 403, "GET", path, target, nil, nil)
	expect(t, app, 403, "PATCH", "/api/admin/users/first-admin", target, demote, nil)
	expect(t, app, 403, "PATCH", "/api/admin/users/first-admin", admin, demote, nil)
	expect(t, app, 404, "GET", "/api/admin/users/no-such-account", admin, nil, nil)
	expect(t, app, 400, "PATCH", path, admin, fiber.Map{"role": "owner"}, nil)
	var account roleAccount
	expect(t, app, 200, "GET", path, admin, nil, &account)
	if account.ID != targetID || account.Username != "target-account" || account.Role != store.RoleUser {
		t.Fatalf("unexpected lookup result: %+v", account)
	}
	var board store.Board
	expect(t, app, 201, "POST", "/api/boards", admin, fiber.Map{"title": "Private board"}, &board)
	expect(t, app, 200, "PATCH", path, admin, promote, &account)
	if account.Role != store.RoleAdministrator {
		t.Fatalf("promotion returned %q", account.Role)
	}
	expect(t, app, 200, "GET", "/api/auth/me", target, nil, &profile)
	if profile.Role != store.RoleAdministrator {
		t.Fatalf("profile after promotion returned %q", profile.Role)
	}
	expect(t, app, 200, "GET", path, target, nil, nil)
	expect(t, app, 404, "GET", "/api/boards/"+board.ID.String(), target, nil, nil)
	expect(t, app, 200, "PATCH", path, admin, demote, nil)
	expect(t, app, 403, "GET", path, target, nil, nil)
	expect(t, app, 403, "PATCH", "/api/admin/users/first-admin", target, demote, nil)
}

func TestInviteCandidates(t *testing.T) {
	app, _, _ := integrationRoutes(t)
	_, owner := registerUser(t, app, "candidate-owner")
	_, memberCookie := registerUser(t, app, "candidate-member")
	friendID, outsider := registerUser(t, app, "candidate_friend")
	registerUser(t, app, "candidatex")

	var board store.Board
	expect(t, app, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Invitations"}, &board)
	base := "/api/boards/" + board.ID.String()
	expect(t, app, 201, "POST", base+"/members", owner, fiber.Map{"username": "candidate-member"}, nil)
	search := base + "/invite-candidates"
	expect(t, app, 401, "GET", search+"?q=ca", nil, nil, nil)
	expect(t, app, 403, "GET", search+"?q=ca", memberCookie, nil, nil)
	expect(t, app, 404, "GET", search+"?q=ca", outsider, nil, nil)
	expect(t, app, 400, "GET", search+"?q=c", owner, nil, nil)

	var matches []map[string]any
	expect(t, app, 200, "GET", search+"?q=CaNdIdAtE", owner, nil, &matches)
	if len(matches) != 2 || matches[0]["id"] != friendID.String() || matches[1]["username"] != "candidatex" ||
		len(matches[0]) != 2 || len(matches[1]) != 2 {
		t.Fatalf("unexpected invite candidates: %v", matches)
	}
	expect(t, app, 200, "GET", search+"?q=candidate_", owner, nil, &matches)
	if len(matches) != 1 || matches[0]["username"] != "candidate_friend" {
		t.Fatalf("underscore did not match literally: %v", matches)
	}
	expect(t, app, 201, "POST", base+"/members", owner, fiber.Map{"username": "candidate_friend"}, nil)
	expect(t, app, 200, "GET", search+"?q=candidate_", owner, nil, &matches)
	if matches == nil || len(matches) != 0 {
		t.Fatalf("new board member still appears in suggestions: %v", matches)
	}
}

func TestBoardAccessAssignmentAndCache(t *testing.T) {
	app, db, cache := integrationRoutes(t)
	ownerID, owner := registerUser(t, app, "owner")
	memberID, invited := registerUser(t, app, "invited")
	outsiderID, outsider := registerUser(t, app, "outsider")

	expect(t, app, 401, "GET", "/api/auth/me", nil, nil, nil)
	expect(t, app, 401, "POST", "/api/auth/login", nil, fiber.Map{"email": "owner@example.test", "password": "not-valid"}, nil)
	login := expect(t, app, 200, "POST", "/api/auth/login", nil, fiber.Map{"email": "owner@example.test", "password": "valid-password"}, nil)
	if len(login) != 1 {
		t.Fatal("login did not issue a session")
	}
	var ownProfile map[string]any
	expect(t, app, 200, "GET", "/api/auth/me", login[0], nil, &ownProfile)
	if ownProfile["id"] != ownerID.String() || ownProfile["password_hash"] != nil {
		t.Fatalf("unexpected profile: %v", ownProfile)
	}
	logout := expect(t, app, 204, "POST", "/api/auth/logout", login[0], nil, nil)
	if len(logout) != 1 || (logout[0].MaxAge >= 0 && !logout[0].Expires.Before(time.Now())) {
		t.Fatal("logout did not expire the cookie")
	}
	res, err := request(app, "POST", "/api/boards", "https://untrusted.test", owner, fiber.Map{"title": "blocked"})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin write returned %d", res.StatusCode)
	}

	var board store.Board
	expect(t, app, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Design"}, &board)
	path := "/api/boards/" + board.ID.String()
	var view boardView
	expect(t, app, 200, "GET", path, owner, nil, &view)
	if view.OwnerID != ownerID || len(view.Members) != 1 || view.Members[0].ID != ownerID {
		t.Fatalf("owner is not a member: %+v", view)
	}
	board.Revision = 1
	key := boardKey(board)
	ttl, err := cache.TTL(t.Context(), key).Result()
	if err != nil || ttl <= 0 || ttl > boardCacheTTL {
		t.Fatalf("cache TTL = %v, %v", ttl, err)
	}
	expect(t, app, 404, "GET", path, outsider, nil, nil)
	expect(t, app, 404, "GET", path+"/lists", invited, nil, nil)

	expect(t, app, 201, "POST", path+"/members", owner, fiber.Map{"username": "invited"}, nil)
	if count, err := cache.Exists(t.Context(), key).Result(); err != nil || count != 0 {
		t.Fatalf("old board cache was not invalidated: %d, %v", count, err)
	}
	expect(t, app, 200, "GET", path, invited, nil, &view)
	if len(view.Members) != 2 {
		t.Fatalf("invited member not reflected in board: %+v", view.Members)
	}
	expect(t, app, 403, "POST", path+"/members", invited, fiber.Map{"username": "outsider"}, nil)
	expect(t, app, 403, "DELETE", path, invited, nil, nil)
	var boards []store.Board
	expect(t, app, 200, "GET", "/api/boards", outsider, nil, &boards)
	if len(boards) != 0 {
		t.Fatalf("outsider sees %d boards", len(boards))
	}
	expect(t, app, 200, "GET", "/api/boards", invited, nil, &boards)
	if len(boards) != 1 || boards[0].ID != board.ID {
		t.Fatalf("invited user sees wrong boards: %+v", boards)
	}
	expect(t, app, 200, "PATCH", path, owner, fiber.Map{"title": "Revised"}, nil)
	expect(t, app, 200, "GET", path, invited, nil, &view)
	if view.Title != "Revised" {
		t.Fatal("board title is stale")
	}

	var list store.List
	expect(t, app, 201, "POST", path+"/lists", invited, fiber.Map{"title": "To do"}, &list)
	listPath := path + "/lists/" + list.ID.String()
	cards := listPath + "/cards"
	expect(t, app, 400, "POST", cards, owner, fiber.Map{"title": "missing assignee"}, nil)
	expect(t, app, 400, "POST", cards, owner, fiber.Map{"title": "nonmember assignee", "assignee_id": outsiderID}, nil)
	var card store.Card
	expect(t, app, 201, "POST", cards, owner, fiber.Map{"title": "Card", "assignee_id": ownerID}, &card)
	cardPath := cards + "/" + card.ID.String()
	expect(t, app, 200, "GET", cardPath, owner, nil, nil)
	expect(t, app, 404, "GET", cardPath, outsider, nil, nil)
	expect(t, app, 400, "PATCH", cardPath, owner, fiber.Map{"assignee_id": nil}, nil)
	expect(t, app, 400, "PATCH", cardPath, owner, fiber.Map{"assignee_id": outsiderID}, nil)
	expect(t, app, 200, "PATCH", cardPath, owner, fiber.Map{"assignee_id": memberID, "due_date": "2026-12-01T09:00:00Z"}, &card)
	wantDueDate := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	if card.AssigneeID != memberID || card.DueDate == nil || !card.DueDate.Equal(wantDueDate) {
		t.Fatalf("card fields not updated: %+v", card)
	}
	expect(t, app, 200, "PATCH", cardPath, owner, fiber.Map{"due_date": nil}, &card)
	if card.DueDate != nil || card.AssigneeID != memberID {
		t.Fatalf("clearing the due date affected the assignee: %+v", card)
	}
	if err := db.Exec("UPDATE cards SET assignee_id = NULL WHERE id = ?", card.ID).Error; err == nil {
		t.Fatal("database allowed a null assignee")
	}
	if err := db.Exec("UPDATE cards SET assignee_id = ? WHERE id = ?", uuid.New(), card.ID).Error; err == nil {
		t.Fatal("database allowed an assignee with no user row")
	}
	var index bool
	if err := db.Raw(`SELECT EXISTS (
		SELECT 1 FROM pg_indexes WHERE schemaname = current_schema()
		AND tablename = 'cards' AND indexdef LIKE '%(assignee_id)%'
	)`).Scan(&index).Error; err != nil || !index {
		t.Fatalf("assignee index missing: %v", err)
	}
	expect(t, app, 204, "DELETE", path, owner, nil, nil)
	expect(t, app, 404, "GET", path, invited, nil, nil)
}

func TestBoardOrdering(t *testing.T) {
	app, _, _ := integrationRoutes(t)
	ownerID, owner := registerUser(t, app, "sorter")
	var board, other store.Board
	expect(t, app, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Board"}, &board)
	expect(t, app, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Other"}, &other)
	path := "/api/boards/" + board.ID.String() + "/lists"
	var source, target, foreign store.List
	expect(t, app, 201, "POST", path, owner, fiber.Map{"title": "Source"}, &source)
	expect(t, app, 201, "POST", path, owner, fiber.Map{"title": "Target"}, &target)
	expect(t, app, 201, "POST", "/api/boards/"+other.ID.String()+"/lists", owner, fiber.Map{"title": "Foreign"}, &foreign)
	sourcePath, targetPath := path+"/"+source.ID.String(), path+"/"+target.ID.String()
	expect(t, app, 200, "PATCH", targetPath, owner, fiber.Map{"position": 0}, &target)
	var lists []listView
	expect(t, app, 200, "GET", path, owner, nil, &lists)
	if len(lists) != 2 || lists[0].ID != target.ID || lists[1].ID != source.ID || lists[0].Position != 0 || lists[1].Position != 1 {
		t.Fatalf("unexpected list order: %+v", lists)
	}

	sourceCards, targetCards := sourcePath+"/cards", targetPath+"/cards"
	const parallelCreates = 6
	outcomes := make(chan error, parallelCreates)
	for i := range parallelCreates {
		go func() {
			res, err := request(app, "POST", sourceCards, testOrigin, owner,
				fiber.Map{"title": fmt.Sprintf("Card %d", i), "assignee_id": ownerID})
			if err == nil {
				defer res.Body.Close()
				if res.StatusCode != http.StatusCreated {
					body, _ := io.ReadAll(res.Body)
					err = fmt.Errorf("create returned %d: %s", res.StatusCode, body)
				}
			}
			outcomes <- err
		}()
	}
	for range parallelCreates {
		if err := <-outcomes; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	var cards []store.Card
	expect(t, app, 200, "GET", sourceCards, owner, nil, &cards)
	checkPositions(t, cards, parallelCreates)
	first := cards[0]
	firstPath := sourceCards + "/" + first.ID.String()
	expect(t, app, 404, "PATCH", firstPath, owner, fiber.Map{"list_id": foreign.ID}, nil)
	expect(t, app, 400, "PATCH", firstPath, owner, fiber.Map{"position": parallelCreates}, nil)
	expect(t, app, 200, "PATCH", firstPath, owner, fiber.Map{"position": 2}, nil)
	expect(t, app, 200, "GET", sourceCards, owner, nil, &cards)
	checkPositions(t, cards, parallelCreates)
	if cards[2].ID != first.ID {
		t.Fatal("card was not reordered within its source list")
	}
	var existing store.Card
	expect(t, app, 201, "POST", targetCards, owner, fiber.Map{"title": "Existing", "assignee_id": ownerID}, &existing)
	expect(t, app, 200, "PATCH", firstPath, owner, fiber.Map{"list_id": target.ID, "position": 0}, nil)
	expect(t, app, 404, "GET", firstPath, owner, nil, nil)
	expect(t, app, 200, "GET", sourceCards, owner, nil, &cards)
	checkPositions(t, cards, parallelCreates-1)
	expect(t, app, 200, "GET", targetCards, owner, nil, &cards)
	checkPositions(t, cards, 2)
	if cards[0].ID != first.ID || cards[1].ID != existing.ID {
		t.Fatalf("card was not inserted in target position: %+v", cards)
	}
	expect(t, app, 204, "DELETE", targetCards+"/"+first.ID.String(), owner, nil, nil)
	expect(t, app, 200, "GET", targetCards, owner, nil, &cards)
	checkPositions(t, cards, 1)
	expect(t, app, 204, "DELETE", targetPath, owner, nil, nil)
	expect(t, app, 200, "GET", path, owner, nil, &lists)
	if len(lists) != 1 || lists[0].ID != source.ID || lists[0].Position != 0 {
		t.Fatalf("deletion failed to compact list positions: %+v", lists)
	}
}

func checkPositions(t *testing.T, cards []store.Card, count int) {
	t.Helper()
	if len(cards) != count {
		t.Fatalf("found %d cards, want %d", len(cards), count)
	}
	for i, card := range cards {
		if card.Position != i {
			t.Fatalf("card %s has position %d, want %d", card.ID, card.Position, i)
		}
	}
}
