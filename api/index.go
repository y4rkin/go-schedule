package handler

import (
	"context"
	_ "embed"
	"html/template"
	"net/http"
	"os"
	"sync"
	"time"
	"strings"
	"strconv"

	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

// Course represents an individual class in a student's schedule
type Course struct {
	ID        string `bson:"id" json:"id"`
	Name      string `bson:"name" json:"name"`
	Day       string `bson:"day" json:"day"`               // options: "Mon", "Tue", "Wed", "Thu", "Fri"
	StartHour string `bson:"start_hour" json:"start_hour"` // ex: "10:40"
	EndHour   string `bson:"end_hour" json:"end_hour"`     // ex: "12:40"
}

// User maps directly to a document in your "users" collection
type User struct {
	Username     string   `bson:"_id"` // uses username as unique MongoDB _id because it's unique and not null (i.e., primary key)
	PasswordHash string   `bson:"password_hash"`
	Schedule     []Course `bson:"schedule"` // embedded courses array (so that we don't need another collection for courses)
}

//go:embed template.html
var htmlContent string
var tmpl = template.Must(template.New("index").Parse(htmlContent))

var (
	mongoClient *mongo.Client
	clientOnce  sync.Once
)

func getCollection() *mongo.Collection {
	clientOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second) // I chose 10 seconds time out here
		defer cancel()
		uri := os.Getenv("MONGODB_URI") // I set it in Vercel (as environment variable)
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
		if err != nil {
			panic(err)
		}
		mongoClient = client
	})
	return mongoClient.Database("ceng495").Collection("users")
}

func Handler(w http.ResponseWriter, r *http.Request) {
	col := getCollection()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 1. Read logged-in state from a secure session cookie
	var currentUser *User
	var loginError string

	if cookie, err := r.Cookie("session_user"); err == nil && cookie.Value != "" {
		_ = col.FindOne(ctx, bson.M{"_id": cookie.Value}).Decode(&currentUser)
	}

	// 2. Handle Form Submissions (POST)
	if r.Method == http.MethodPost {
		action := r.FormValue("action")

		switch action {
		case "login_register":
			username := r.FormValue("username")
			password := r.FormValue("password")

			var existing User
			err := col.FindOne(ctx, bson.M{"_id": username}).Decode(&existing)

			if err == mongo.ErrNoDocuments { // if user does not exist
				// register new user
				hash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
				newUser := User{
					Username:     username,
					PasswordHash: string(hash),
					Schedule:     []Course{},
				}
				col.InsertOne(ctx, newUser)
				http.SetCookie(w, &http.Cookie{Name: "session_user", Value: username, Path: "/"})
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			} else if err == nil { // if user exists
				// verify password
				if bcrypt.CompareHashAndPassword([]byte(existing.PasswordHash), []byte(password)) == nil {
					http.SetCookie(w, &http.Cookie{Name: "session_user", Value: username, Path: "/"})
					http.Redirect(w, r, "/", http.StatusSeeOther)
					return
				}
				// Password incorrect
				loginError = "Incorrect password"
				currentUser = nil
			} else {
				loginError = "DB Error: " + err.Error()
				currentUser = nil
			}

		case "add_class":
			if currentUser != nil {
				from := r.FormValue("from")
				to := r.FormValue("to")

				startHour, _ := strconv.Atoi(strings.Split(from, ":")[0])
				endHour, _ := strconv.Atoi(strings.Split(to, ":")[0])

				if endHour > startHour {
					newCourse := Course{
						ID:        uuid.New().String(),
						Name:      r.FormValue("name"),
						Day:       r.FormValue("day"),
						StartHour: from,
						EndHour:   to,
					}
					col.UpdateOne(ctx, bson.M{"_id": currentUser.Username}, bson.M{"$push": bson.M{"schedule": newCourse}})
				}
				
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}

		case "remove_class":
			if currentUser != nil {
				courseID := r.FormValue("course_id")
				col.UpdateOne(ctx, bson.M{"_id": currentUser.Username}, bson.M{"$pull": bson.M{"schedule": bson.M{"id": courseID}}})
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
		}
	}

	// 3. Render HTML
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	
	tmpl.Execute(w, map[string]interface{}{
		"User":       currentUser,
		"LoginError": loginError,
		"StartHours": []string{"8:40", "9:40", "10:40", "11:40", "12:40", "13:40", "14:40", "15:40", "16:40"},
		"EndHours":   []string{"9:30", "10:30", "11:30", "12:30", "13:30", "14:30", "15:30", "16:30", "17:30"},
		"Days":       []string{"Mon", "Tue", "Wed", "Thu", "Fri"},
		
		// X-Coordinate: Maps "Mon" to column 2, "Tue" to column 3...
		"GetCol": func(day string) int {
			cols := map[string]int{"Mon": 2, "Tue": 3, "Wed": 4, "Thu": 5, "Fri": 6}
			return cols[day]
		},
		
		// Y-Coordinate: Row 1 is headers. 8:40 is Row 2 (8-6=2). 9:40 is Row 3 (9-6=3).
		"GetRow": func(hour string) int {
			h, _ := strconv.Atoi(strings.Split(hour, ":")[0])
			return h - 6 
		},
		
		// Height: If class is 9:40 to 12:30, it spans 3 rows (12 - 9 = 3).
		"GetSpan": func(start, end string) int {
			s, _ := strconv.Atoi(strings.Split(start, ":")[0])
			e, _ := strconv.Atoi(strings.Split(end, ":")[0])
			return e - s
		},
	})
}
