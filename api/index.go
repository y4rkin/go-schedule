package handler

import (
	"context"
	_ "embed"
	"html/template"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

type Course struct {
	ID string `bson:"id" json:"id"`
	Name string `bson:"name" json:"name"`
	Day string `bson:"day" json:"day"` // options: "Mon", "Tue", "Wed", "Thu", "Fri"
	StartHour string `bson:"start_hour" json:"start_hour"` // ex: "10:40"
	EndHour string `bson:"end_hour" json:"end_hour"` // ex: "12:40"
	Color string `bson:"color" json:"color"`
}

type User struct {
	Username string  `bson:"_id"` // uses username as MongoDB _id because it's unique and not null (so primary key)
	PasswordHash string  `bson:"password_hash"`
	Schedule []Course `bson:"schedule"` // embedded courses array (so that we don't need another collection for courses)
}

//go:embed template.html
var htmlContent string
var tmpl = template.Must(template.New("index").Parse(htmlContent))

var (
	mongoClient *mongo.Client
	clientOnce  sync.Once
)

// The time format is H:MM for single-digit hours and HH:MM for double-digit hours.
func extractHour(timeStr string) int {
		if len(timeStr) == 4 { // H:MM
			return int(timeStr[0] - '0')
		} else if len(timeStr) == 5 { // HH:MM
			return int((timeStr[0] - '0')*10 + (timeStr[1] - '0'))
		}
		return 0
}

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

	// check if user is logged in by checking the cookie
	var currentUser *User
	var loginError string

	if cookie, err := r.Cookie("session_user"); err == nil && cookie.Value != "" {
		_ = col.FindOne(ctx, bson.M{"_id": cookie.Value}).Decode(&currentUser)
	}

	// handle form submissions (POST requests)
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

		case "logout":

			http.SetCookie(w, &http.Cookie{Name:   "session_user", Value:  "", Path:   "/", MaxAge: -1,}) 
			http.Redirect(w, r, "/", http.StatusSeeOther)

			return

		case "add_class":
			if currentUser != nil {
				// check time range before adding the course
				from := r.FormValue("from")
				to := r.FormValue("to")

				startHour := extractHour(from)
				endHour := extractHour(to)

				if endHour > startHour {
					newCourse := Course{
						ID: uuid.New().String(),
						Name: r.FormValue("name"),
						Day: r.FormValue("day"),
						StartHour: from,
						EndHour: to,
						Color: r.FormValue("color"),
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

	// render HTML template
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	
	tmpl.Execute(w, map[string]interface{}{
		"User": currentUser,
		"LoginError": loginError,
		"StartHours": []string{"8:40", "9:40", "10:40", "11:40", "12:40", "13:40", "14:40", "15:40", "16:40"},
		"EndHours": []string{"9:30", "10:30", "11:30", "12:30", "13:30", "14:30", "15:30", "16:30", "17:30"},
		"Days": []string{"Mon", "Tue", "Wed", "Thu", "Fri"},
		
		"GetCol": func(day string) int {
			switch day {
				case "Mon": return 2
				case "Tue": return 3
				case "Wed": return 4
				case "Thu": return 5
				case "Fri": return 6
			}
			return 1
		},
		
		"GetRow": func(hour string) int {
			return extractHour(hour) - 6 
		},

		"GetSpan": func(start, end string) int {
			return extractHour(end) - extractHour(start)
		},
	})
}
