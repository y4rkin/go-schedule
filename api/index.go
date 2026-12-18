package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

type Course struct {
	ID        string `bson:"id" json:"id"`
	Name      string `bson:"name" json:"name"`
	Day       string `bson:"day" json:"day"`               // options: "Mon", "Tue", "Wed", "Thu", "Fri"
	StartHour string `bson:"start_hour" json:"start_hour"` // ex: "10:40"
	EndHour   string `bson:"end_hour" json:"end_hour"`     // ex: "12:40"
	Color     string `bson:"color" json:"color"`
}

type User struct {
	Username     string   `bson:"_id"` // uses username as MongoDB _id because it's unique and not null (so primary key)
	PasswordHash string   `bson:"password_hash"`
	Schedule     []Course `bson:"schedule"`           // embedded courses array (so that we don't need another collection for courses)
	Sessions     []string `bson:"sessions,omitempty"` // SHA-256 hashes of the active session tokens
}

type colorOption struct {
	Name string
	Hex  string
}

// pageData is everything the template needs to render the page.
type pageData struct {
	User       *User
	LoginError string
	ClassError string
	Days       []string
	StartHours []string
	EndHours   []string
	Colors     []colorOption
}

const (
	sessionCookie  = "session"
	sessionMaxAge  = 30 * 24 * 60 * 60 // 30 days, in seconds
	maxSessions    = 5                 // active sessions kept per user (oldest are dropped)
	maxUsernameLen = 32                // characters
	maxPasswordLen = 72                // bytes
	maxCrsNameLen  = 32                // characters
	maxBodyBytes   = 1 << 16
)

var (
	days       = []string{"Mon", "Tue", "Wed", "Thu", "Fri"}
	startHours = []string{"8:40", "9:40", "10:40", "11:40", "12:40", "13:40", "14:40", "15:40", "16:40"}
	endHours   = []string{"9:30", "10:30", "11:30", "12:30", "13:30", "14:30", "15:30", "16:30", "17:30"}
	colors     = []colorOption{
		{"Blue", "#62C5EA"},
		{"Magenta", "#E173D6"},
		{"Green", "#83CE7C"},
		{"Orange", "#FDA556"},
		{"Yellow", "#FDE033"},
		{"Lavender", "#A892E5"},
		{"Grey", "#A0A4A8"},
		{"Pink", "#FFC0CB"},
		{"Turquoise", "#55E3C3"},
		{"Gold", "#F1CC5A"},
		{"Pale Blue", "#BCE3EC"},
		{"Pale Yellow", "#EBE189"},
		{"Pale Green", "#B7E3B9"},
		{"Pale Orange", "#FDCF9A"},
		{"Pale Cyan", "#A7E9E0"},
		{"Light Grey", "#D2D7D9"},
	}
)

//go:embed template.html
var htmlContent string

var tmpl = template.Must(template.New("index").Funcs(template.FuncMap{
	"col":  dayColumn,
	"row":  hourRow,
	"span": hourSpan,
}).Parse(htmlContent))

// getCollection connects to MongoDB once per instance and caches the result.
var getCollection = sync.OnceValues(func() (*mongo.Collection, error) {
	uri := os.Getenv("MONGODB_URI") // I set it as an environment variable
	if uri == "" {
		return nil, errors.New("MONGODB_URI is not set")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, err
	}
	return client.Database("ceng495").Collection("users"), nil
})

// The time format is H:MM for single-digit hours and HH:MM for double-digit hours.
func extractHour(timeStr string) int {
	if len(timeStr) == 4 { // H:MM
		return int(timeStr[0] - '0')
	} else if len(timeStr) == 5 { // HH:MM
		return int((timeStr[0]-'0')*10 + (timeStr[1] - '0'))
	}
	return 0
}

func dayColumn(day string) int {
	switch day {
	case "Mon":
		return 2
	case "Tue":
		return 3
	case "Wed":
		return 4
	case "Thu":
		return 5
	case "Fri":
		return 6
	}
	return 1
}

func hourRow(hour string) int {
	return extractHour(hour) - 6
}

func hourSpan(start, end string) int {
	return extractHour(end) - extractHour(start)
}

func Handler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	col, err := getCollection()
	if err != nil {
		internalError(w, "connect to database", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	user, tokenHash, err := loadSession(ctx, col, r)
	if err != nil {
		internalError(w, "load session", err)
		return
	}

	data := pageData{
		User:       user,
		Days:       days,
		StartHours: startHours,
		EndHours:   endHours,
		Colors:     colors,
	}

	// handle form submissions (POST requests)
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := r.ParseForm(); err != nil {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}

		action := r.FormValue("action")
		switch action {
		case "login_register":
			data.LoginError, err = loginOrRegister(ctx, w, col, r.FormValue("username"), r.FormValue("password"))
			if data.LoginError != "" {
				data.User = nil // show an unmodifiable empty schedule
			}
		case "logout":
			err = logout(ctx, w, col, user, tokenHash)
		case "add_class":
			if user != nil {
				data.ClassError, err = addClass(ctx, col, user.Username, r)
			}
		case "remove_class":
			if user != nil {
				err = removeClass(ctx, col, user.Username, r.FormValue("course_id"))
			}
		}
		if err != nil {
			internalError(w, "handle "+action, err)
			return
		}
		if data.LoginError == "" && data.ClassError == "" {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}

	// render into a buffer first so a template error never sends a half-written page
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		internalError(w, "render page", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

// loginOrRegister logs the user in, or registers them if the username is new.
// It returns a message for the user when the attempt is rejected.
func loginOrRegister(ctx context.Context, w http.ResponseWriter, col *mongo.Collection, username, password string) (string, error) {
	username = strings.TrimSpace(username)
	switch {
	case username == "" || password == "":
		return "Username and password are required.", nil
	case utf8.RuneCountInString(username) > maxUsernameLen:
		return fmt.Sprintf("Username must be at most %d characters.", maxUsernameLen), nil
	case len(password) > maxPasswordLen:
		return fmt.Sprintf("Password must be at most %d bytes.", maxPasswordLen), nil
	}

	var existing User
	err := col.FindOne(ctx, bson.M{"_id": username},
		options.FindOne().SetProjection(bson.M{"password_hash": 1})).Decode(&existing)
	if errors.Is(err, mongo.ErrNoDocuments) { // if user does not exist, register
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return "", err
		}
		token := rand.Text()
		_, err = col.InsertOne(ctx, User{
			Username:     username,
			PasswordHash: string(hash),
			Schedule:     []Course{},
			Sessions:     []string{hashToken(token)},
		})
		if mongo.IsDuplicateKeyError(err) { // someone registered the same name at the same moment
			return "That username was registered just now. Please try again.", nil
		}
		if err != nil {
			return "", err
		}
		setSessionCookie(w, encodeSession(username, token), sessionMaxAge)
		return "", nil
	}
	if err != nil {
		return "", err
	}

	// user exists: verify password
	if bcrypt.CompareHashAndPassword([]byte(existing.PasswordHash), []byte(password)) != nil {
		return "Incorrect password", nil
	}
	token := rand.Text()
	_, err = col.UpdateOne(ctx, bson.M{"_id": username}, bson.M{"$push": bson.M{"sessions": bson.M{
		"$each":  bson.A{hashToken(token)},
		"$slice": -maxSessions,
	}}})
	if err != nil {
		return "", err
	}
	setSessionCookie(w, encodeSession(username, token), sessionMaxAge)
	return "", nil
}

func logout(ctx context.Context, w http.ResponseWriter, col *mongo.Collection, user *User, tokenHash string) error {
	setSessionCookie(w, "", -1)
	if user == nil {
		return nil
	}
	_, err := col.UpdateOne(ctx, bson.M{"_id": user.Username}, bson.M{"$pull": bson.M{"sessions": tokenHash}})
	return err
}

// addClass validates the form and appends the class to the user's schedule.
// It returns a message for the user when the class is rejected.
func addClass(ctx context.Context, col *mongo.Collection, username string, r *http.Request) (string, error) {
	name := strings.TrimSpace(r.FormValue("name"))
	day := r.FormValue("day")
	from := r.FormValue("from")
	to := r.FormValue("to")
	color := r.FormValue("color")

	// slot i starts at hour 8+i and slot j ends at hour 9+j
	i := slices.Index(startHours, from)
	j := slices.Index(endHours, to)

	switch {
	case name == "":
		return "Class name is required.", nil
	case utf8.RuneCountInString(name) > maxCrsNameLen:
		return fmt.Sprintf("Class name must be at most %d characters.", maxCrsNameLen), nil
	case !slices.Contains(days, day),
		i < 0,
		j < 0,
		!slices.ContainsFunc(colors, func(c colorOption) bool { return c.Hex == color }):
		return "Invalid class details.", nil
	case j < i:
		return "The class end time must be later than the start time.", nil
	}

	// Push only if no class on the same day overlaps the new one.
	res, err := col.UpdateOne(ctx,
		bson.M{
			"_id": username,
			"schedule": bson.M{"$not": bson.M{"$elemMatch": bson.M{
				"day":        day,
				"start_hour": bson.M{"$in": startHours[:j+1]}, // starts before the new class ends
				"end_hour":   bson.M{"$in": endHours[i:]},     // ends after the new class starts
			}}},
		},
		bson.M{"$push": bson.M{"schedule": Course{
			ID:        rand.Text(),
			Name:      name,
			Day:       day,
			StartHour: from,
			EndHour:   to,
			Color:     color,
		}}})
	if err != nil {
		return "", err
	}
	if res.MatchedCount == 0 {
		return "This time slot conflicts with another class on your schedule.", nil		
	}
	return "", nil
}

func removeClass(ctx context.Context, col *mongo.Collection, username, courseID string) error {
	_, err := col.UpdateOne(ctx, bson.M{"_id": username}, bson.M{"$pull": bson.M{"schedule": bson.M{"id": courseID}}})
	return err
}

// loadSession returns the logged-in user (nil if there is none) and the hash
// of their session token. The cookie holds the username and a random token;
// only the token's hash is stored, so a leaked database can't be used to log in.
func loadSession(ctx context.Context, col *mongo.Collection, r *http.Request) (*User, string, error) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, "", nil
	}
	username, token, ok := decodeSession(cookie.Value)
	if !ok {
		return nil, "", nil
	}
	tokenHash := hashToken(token)

	var user User
	err = col.FindOne(ctx, bson.M{"_id": username, "sessions": tokenHash},
		options.FindOne().SetProjection(bson.M{"schedule": 1})).Decode(&user)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return &user, tokenHash, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// encodeSession builds the cookie value "base64(username).token". The username
// is encoded because it may contain characters that are not allowed in cookies.
func encodeSession(username, token string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(username)) + "." + token
}

func decodeSession(value string) (username, token string, ok bool) {
	encoded, token, ok := strings.Cut(value, ".")
	if !ok || token == "" {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return "", "", false
	}
	return string(raw), token, true
}

func setSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,                 // not readable from JavaScript
		Secure:   true,                 // only sent over HTTPS
		SameSite: http.SameSiteLaxMode, // not sent with cross-site form posts (CSRF)
	})
}

// internalError logs the real error and shows the user a generic message.
func internalError(w http.ResponseWriter, msg string, err error) {
	slog.Error(msg, "err", err)
	http.Error(w, "Something went wrong. Please try again.", http.StatusInternalServerError)
}
