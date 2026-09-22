package main

import (
	"log"
	"os"

	"github.com/gofiber/fiber/v3"

	"github.com/baiello/brice-os/static"
	"github.com/baiello/brice-os/templates"
)

func listenAddress(port string) string {
	if port == "" {
		port = "8080"
	}

	return ":" + port
}

func send(c fiber.Ctx, contentType string, body []byte) error {
	c.Set(fiber.HeaderContentType, contentType)

	return c.Send(body)
}

func login(c fiber.Ctx) error {
	page, err := templates.RenderLogin(c.Context(), templates.English)
	if err != nil {
		log.Printf("sign-in page: %v", err)

		return fiber.ErrInternalServerError
	}

	return send(c, fiber.MIMETextHTMLCharsetUTF8, page)
}

func newApp() *fiber.App {
	app := fiber.New()

	app.Get("/", login)
	app.Get("/login", login)

	app.Get("/static/app.css", func(c fiber.Ctx) error {
		return send(c, "text/css; charset=utf-8", static.AppCSS)
	})

	return app
}

func main() {
	log.Fatal(newApp().Listen(listenAddress(os.Getenv("PORT"))))
}
