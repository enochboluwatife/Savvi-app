package main

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

type Transaction struct {
	ID        int       `json:"id"`
	GoalID    int       `json:"goal_id"`
	Amount    float64   `json:"amount"`
	Type      string    `json:"type"`
	Date      time.Time `json:"date"`
	Note      string    `json:"note"`
}

type User struct {
	ID           int       `json:"id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

type SavingsGoal struct {
	ID            int       `json:"id"`
	Name          string    `json:"name"`
	TargetAmount  float64   `json:"target_amount"`
	CurrentAmount float64   `json:"current_amount"`
	Deadline      time.Time `json:"deadline"`
	CreatedAt     time.Time `json:"created_at"`
}

type SavingsApp struct {
	DB *sql.DB
}

func NewSavingsApp(connStr string) (*SavingsApp, error) {
	db, err := sql.Open("postgres", connStr)
	if err != nil {
		return nil, err
	}

	if err = db.Ping(); err != nil {
		return nil, err
	}

	app := &SavingsApp{DB: db}
	if err := app.initDB(); err != nil {
		return nil, err
	}

	return app, nil
}

func (app *SavingsApp) initDB() error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS savings_goals (
			id SERIAL PRIMARY KEY,
			name VARCHAR(255) NOT NULL,
			target_amount DECIMAL(10,2) NOT NULL,
			current_amount DECIMAL(10,2) DEFAULT 0,
			deadline DATE NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS transactions (
			id SERIAL PRIMARY KEY,
			goal_id INTEGER REFERENCES savings_goals(id) ON DELETE CASCADE,
			amount DECIMAL(10,2) NOT NULL,
			type VARCHAR(20) NOT NULL,
			note TEXT,
			date TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS users (
			id SERIAL PRIMARY KEY,
			email VARCHAR(255) UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
	}

	for _, query := range queries {
		if _, err := app.DB.Exec(query); err != nil {
			return err
		}
	}

	log.Println("✓ Database initialized successfully")
	return nil
}

func (app *SavingsApp) FetchGoals() ([]SavingsGoal, error) {
	query := `SELECT id, name, target_amount, current_amount, deadline, created_at 
              FROM savings_goals ORDER BY id`

	rows, err := app.DB.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	goals := []SavingsGoal{}
	for rows.Next() {
		var goal SavingsGoal
		if err := rows.Scan(&goal.ID, &goal.Name, &goal.TargetAmount, &goal.CurrentAmount, &goal.Deadline, &goal.CreatedAt); err != nil {
			return nil, err
		}
		goals = append(goals, goal)
	}
	return goals, nil
}

func (app *SavingsApp) CreateGoal(name string, target float64, deadline time.Time) (int, error) {
	query := `INSERT INTO savings_goals (name, target_amount, deadline) 
	          VALUES ($1, $2, $3) RETURNING id`

	var id int
	err := app.DB.QueryRow(query, name, target, deadline).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (app *SavingsApp) AddTransaction(goalID int, amount float64, transType, note string) error {
	tx, err := app.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Insert transaction
	_, err = tx.Exec(
		`INSERT INTO transactions (goal_id, amount, type, note) VALUES ($1, $2, $3, $4)`,
		goalID, amount, transType, note,
	)
	if err != nil {
		return err
	}

	// Update goal amount
	var updateQuery string
	if transType == "deposit" {
		updateQuery = `UPDATE savings_goals SET current_amount = current_amount + $1 WHERE id = $2`
		log.Printf("✓ Deposited $%.2f\n", amount)
	} else {
		updateQuery = `UPDATE savings_goals SET current_amount = current_amount - $1 WHERE id = $2`
		log.Printf("✓ Withdrew $%.2f\n", amount)
	}

	_, err = tx.Exec(updateQuery, amount, goalID)
	if err != nil {
		return err
	}

	return tx.Commit()
}

func (app *SavingsApp) FetchTransactions(goalID int) ([]Transaction, error) {
	query := `SELECT id, goal_id, amount, type, note, date 
	          FROM transactions WHERE goal_id = $1 ORDER BY date DESC`

	rows, err := app.DB.Query(query, goalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	transactions := []Transaction{}
	for rows.Next() {
		var trans Transaction
		err := rows.Scan(&trans.ID, &trans.GoalID, &trans.Amount, &trans.Type, &trans.Note, &trans.Date)
		if err != nil {
			return nil, err
		}
		transactions = append(transactions, trans)
	}
	return transactions, nil
}

func (app *SavingsApp) GetTotalSavings() (float64, error) {
	var total float64
	err := app.DB.QueryRow(`SELECT COALESCE(SUM(current_amount), 0) FROM savings_goals`).Scan(&total)
	return total, err
}

func (app *SavingsApp) GetGoalStatsData(goalID int) (map[string]interface{}, error) {
	var name string
	var totalDeposits, totalWithdrawals float64
	var transactionCount int

	err := app.DB.QueryRow(`SELECT name FROM savings_goals WHERE id = $1`, goalID).Scan(&name)
	if err != nil {
		return nil, fmt.Errorf("goal not found")
	}

	app.DB.QueryRow(`
		SELECT COALESCE(SUM(amount), 0) 
		FROM transactions 
		WHERE goal_id = $1 AND type = 'deposit'`, goalID).Scan(&totalDeposits)

	app.DB.QueryRow(`
		SELECT COALESCE(SUM(amount), 0) 
		FROM transactions 
		WHERE goal_id = $1 AND type = 'withdrawal'`, goalID).Scan(&totalWithdrawals)

	app.DB.QueryRow(`
		SELECT COUNT(*) 
		FROM transactions 
		WHERE goal_id = $1`, goalID).Scan(&transactionCount)

	stats := map[string]interface{}{
		"name":            name,
		"total_deposits":  totalDeposits,
		"total_withdraws": totalWithdrawals,
		"net_savings":     totalDeposits - totalWithdrawals,
		"transaction_count": transactionCount,
	}
	return stats, nil
}

func (app *SavingsApp) DeleteGoal(goalID int) error {
	result, err := app.DB.Exec(`DELETE FROM savings_goals WHERE id = $1`, goalID)
	if err != nil {
		return err
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("goal not found")
	}

	log.Println("✓ Goal deleted successfully")
	return nil
}

// Auth helpers
func hashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(bytes), err
}

func checkPassword(hash, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}

func jwtSecret() []byte {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		// In dev, allow default but log a warning
		log.Println("WARNING: JWT_SECRET not set; using default insecure secret for development")
		secret = "dev-insecure-secret"
	}
	return []byte(secret)
}

func generateJWT(userID int, email string) (string, error) {
	claims := jwt.MapClaims{
		"sub": userID,
		"email": email,
		"exp": time.Now().Add(24 * time.Hour).Unix(),
		"iat": time.Now().Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(jwtSecret())
}

func main() {
	// Load environment variables from .env if present (dev convenience)
	_ = godotenv.Load()

	// Database connection string
	// Prefer DATABASE_URL from environment for security and flexibility.
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		connStr = os.Getenv("POSTGRES_URL")
	}
	if connStr == "" {
		log.Fatal("DATABASE_URL is not set. Create a .env file or export DATABASE_URL.")
	}

	app, err := NewSavingsApp(connStr)
	if err != nil {
		log.Fatal("Failed to connect to database:", err)
	}
	defer app.DB.Close()

	log.Println("✓ Connected to PostgreSQL database")

	r := gin.Default()
	// Basic CORS (adjust as needed for your frontend domain)
	r.Use(cors.Default())

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// Auth routes
	r.POST("/auth/signup", func(c *gin.Context) {
		var req struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := c.BindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		if req.Email == "" || req.Password == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "email and password are required"})
			return
		}
		pwHash, err := hashPassword(req.Password)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to hash password"})
			return
		}
		var id int
		err = app.DB.QueryRow(
			`INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id`,
			req.Email, pwHash,
		).Scan(&id)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "email may already be registered"})
			return
		}
		token, err := generateJWT(id, req.Email)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create token"})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"id": id, "email": req.Email, "token": token})
	})

	r.POST("/auth/login", func(c *gin.Context) {
		var req struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := c.BindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		var id int
		var pwHash string
		err := app.DB.QueryRow(`SELECT id, password_hash FROM users WHERE email = $1`, req.Email).Scan(&id, &pwHash)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
			return
		}
		if err := checkPassword(pwHash, req.Password); err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
			return
		}
		token, err := generateJWT(id, req.Email)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create token"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": id, "email": req.Email, "token": token})
	})

	// Create goal
	r.POST("/goals", func(c *gin.Context) {
		var req struct {
			Name         string  `json:"name"`
			TargetAmount float64 `json:"target_amount"`
			Months       int     `json:"months"`
		}
		if err := c.BindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		if req.Name == "" || req.TargetAmount <= 0 || req.Months < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "name, target_amount > 0, months >= 0 required"})
			return
		}
		deadline := time.Now().AddDate(0, req.Months, 0)
		id, err := app.CreateGoal(req.Name, req.TargetAmount, deadline)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"id": id, "name": req.Name, "target_amount": req.TargetAmount, "deadline": deadline})
	})

	// List goals
	r.GET("/goals", func(c *gin.Context) {
		goals, err := app.FetchGoals()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, goals)
	})

	// Add deposit
	r.POST("/goals/:id/deposits", func(c *gin.Context) {
		var req struct {
			Amount float64 `json:"amount"`
			Note   string  `json:"note"`
		}
		if err := c.BindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		var goalID int
		if _, err := fmt.Sscanf(c.Param("id"), "%d", &goalID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid goal id"})
			return
		}
		if req.Amount <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "amount must be > 0"})
			return
		}
		if err := app.AddTransaction(goalID, req.Amount, "deposit", req.Note); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "deposit recorded"})
	})

	// Add withdrawal
	r.POST("/goals/:id/withdrawals", func(c *gin.Context) {
		var req struct {
			Amount float64 `json:"amount"`
			Note   string  `json:"note"`
		}
		if err := c.BindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		var goalID int
		if _, err := fmt.Sscanf(c.Param("id"), "%d", &goalID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid goal id"})
			return
		}
		if req.Amount <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "amount must be > 0"})
			return
		}
		if err := app.AddTransaction(goalID, req.Amount, "withdrawal", req.Note); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "withdrawal recorded"})
	})

	// Transactions for a goal
	r.GET("/goals/:id/transactions", func(c *gin.Context) {
		var goalID int
		if _, err := fmt.Sscanf(c.Param("id"), "%d", &goalID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid goal id"})
			return
		}
		items, err := app.FetchTransactions(goalID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, items)
	})

	// Total savings across all goals
	r.GET("/savings/total", func(c *gin.Context) {
		total, err := app.GetTotalSavings()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"total": total})
	})

	// Stats for a goal
	r.GET("/goals/:id/stats", func(c *gin.Context) {
		var goalID int
		if _, err := fmt.Sscanf(c.Param("id"), "%d", &goalID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid goal id"})
			return
		}
		stats, err := app.GetGoalStatsData(goalID)
		if err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, stats)
	})

	// Delete a goal
	r.DELETE("/goals/:id", func(c *gin.Context) {
		var goalID int
		if _, err := fmt.Sscanf(c.Param("id"), "%d", &goalID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid goal id"})
			return
		}
		if err := app.DeleteGoal(goalID); err != nil {
			if err.Error() == "goal not found" {
				c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "deleted"})
	})

	// Start server
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("API listening on :%s", port)
	if err := r.Run(":" + port); err != nil {
		log.Fatal(err)
	}
}