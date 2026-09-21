package main

import (
	"log"
	"os"

	"github.com/gofiber/fiber/v3"
)

// listenAddress returns the address the server listens on, built from the PORT
// environment variable. Scalingo sets PORT at runtime; it falls back to 8080.
func listenAddress(port string) string {
	if port == "" {
		port = "8080"
	}

	return ":" + port
}

func main() {
	app := fiber.New()

	app.Get("/", func(c fiber.Ctx) error {
		return c.SendString("Hello Brice OS")
	})

	log.Fatal(app.Listen(listenAddress(os.Getenv("PORT"))))
}
