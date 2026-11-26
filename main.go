package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	_ "github.com/lib/pq"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"
)

//go:embed schema.sql
var schema string

const mismatch = "SELECT count(*) FROM orders WHERE city IS DISTINCT FROM address->>'city' OR zip IS DISTINCT FROM address->>'zip'"

func migrate(db *sql.DB) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var locked bool
	if err = conn.QueryRowContext(ctx, "select pg_try_advisory_lock(194728)").Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return errors.New("another backfill is active")
	}
	defer conn.ExecContext(ctx, "select pg_advisory_unlock(194728)")
	for {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		var processed int
		err = tx.QueryRow(`WITH batch AS MATERIALIZED (
    SELECT id FROM orders WHERE id>(SELECT last_id FROM migration) ORDER BY id LIMIT 100 FOR UPDATE
   ), updated AS (
    UPDATE orders o SET city=o.address->>'city',zip=o.address->>'zip' FROM batch b WHERE o.id=b.id RETURNING o.id
   ), checkpoint AS (
    UPDATE migration SET last_id=coalesce((SELECT max(id) FROM updated),last_id)
   ) SELECT count(*) FROM updated`).Scan(&processed)
		if err != nil {
			tx.Rollback()
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		if processed == 0 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func service(db *sql.DB) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/order", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.URL.Query().Get("id"))
		if err != nil || id < 1 {
			http.Error(w, "invalid id", 400)
			return
		}
		if r.Method == "POST" {
			var change struct {
				City string
				Zip  string
			}
			if err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&change); err != nil || change.City == "" || change.Zip == "" {
				http.Error(w, "provide city and zip", 400)
				return
			}
			query := "UPDATE orders SET address=jsonb_build_object('city',$2::text,'zip',$3::text) WHERE id=$1"
			if r.URL.Query().Get("writer") == "new" {
				query = "UPDATE orders SET city=$2,zip=$3 WHERE id=$1"
			}
			result, err := db.Exec(query, id, change.City, change.Zip)
			if err != nil {
				http.Error(w, "write failed", 500)
				return
			}
			n, _ := result.RowsAffected()
			if n == 0 {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(204)
			return
		}
		if r.Method != "GET" {
			http.Error(w, "method", 405)
			return
		}
		var addr string
		err = db.QueryRow("SELECT CASE WHEN structured_reads THEN jsonb_build_object('city',city,'zip',zip) ELSE address END FROM orders CROSS JOIN migration WHERE id=$1", id).Scan(&addr)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "read failed", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, addr)
	})
	return http.ListenAndServe("127.0.0.1:8074", mux)
}
func run() error {
	if len(os.Args) != 2 {
		return errors.New("choose seed, plan, run, status, verify, cutover, rollback or serve")
	}
	db, err := sql.Open("postgres", os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	switch os.Args[1] {
	case "seed":
		_, err = db.Exec(schema)
	case "plan":
		fmt.Println("Backfill 100 locked rows per transaction. Verify before switching reads.")
	case "run":
		return migrate(db)
	case "serve":
		return service(db)
	case "verify", "cutover":
		var count int
		if err = db.QueryRow(mismatch).Scan(&count); err != nil {
			return err
		}
		fmt.Printf("mismatches=%d\n", count)
		if count != 0 {
			return errors.New("incomplete migration")
		}
		if os.Args[1] == "cutover" {
			_, err = db.Exec("UPDATE migration SET structured_reads=true")
		}
	case "rollback":
		_, err = db.Exec("UPDATE migration SET structured_reads=false")
	case "status":
		var id int
		var active bool
		err = db.QueryRow("SELECT last_id,structured_reads FROM migration").Scan(&id, &active)
		if err == nil {
			fmt.Printf("checkpoint=%d structured_reads=%t\n", id, active)
		}
	default:
		return errors.New("unknown command")
	}
	return err
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
