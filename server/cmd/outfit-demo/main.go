// Command outfit-demo ranks a fictional wardrobe using the API's fallback service.
package main

import (
	"flag"
	"fmt"
	"os"

	"go.uber.org/zap"

	"outfitstyle/server/internal/core/application/services"
	"outfitstyle/server/internal/core/domain"
)

func main() {
	exclude := flag.String("exclude", "", "Исключить вещь по названию, например: ботинки")
	flag.Parse()

	var wardrobe []domain.CandidateLite
	names := make(map[domain.ID]string)
	excluded := make(map[domain.ID]bool)
	add := func(category, name string, minTemp, maxTemp int, rainOK bool) {
		id := domain.NewID()
		names[id] = name
		if name == *exclude {
			excluded[id] = true
		}
		wardrobe = append(wardrobe, domain.CandidateLite{
			ID: id, Category: category, Source: "user", Style: "casual",
			MinTemp: &minTemp, MaxTemp: &maxTemp, RainOK: rainOK,
		})
	}
	add("upper", "футболка", 20, 32, false)
	add("upper", "свитер", 0, 12, true)
	add("lower", "шорты", 20, 32, false)
	add("lower", "джинсы", 0, 12, true)
	add("footwear", "сандалии", 20, 32, false)
	add("footwear", "ботинки", 0, 12, true)
	add("footwear", "кроссовки", 12, 19, true)

	if *exclude != "" && len(excluded) == 0 {
		fmt.Fprintf(os.Stderr, "В гардеробе нет вещи %q\n", *exclude)
		os.Exit(2)
	}

	ranker := services.NewFallbackRecommendationService(zap.NewNop())
	for _, weather := range []domain.WeatherSnapshot{
		{Temperature: 26, FeelsLike: 26, WeatherMain: "Clear"},
		{Temperature: 6, FeelsLike: 6, WeatherMain: "Rain"},
	} {
		result := ranker.Rank(weather, wardrobe, excluded, "casual", 2, "")
		fmt.Printf("%+.0f °C (%s)", weather.Temperature, weather.WeatherMain)
		for _, category := range []string{"upper", "lower", "footwear"} {
			items := result.Rankings[category]
			if len(items) > 0 {
				fmt.Printf(" · %s", names[items[0].ID])
			}
		}
		fmt.Println()
	}
}
