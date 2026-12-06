package server

import (
	"net/url"
	"sort"
	"strconv"
)

type paginationPage struct {
	Number  int
	URL     string
	Current bool
	Gap     bool
}

func paginationPages(current, total int, path string, query url.Values) []paginationPage {
	if total <= 1 {
		return nil
	}
	if current < 1 {
		current = 1
	}
	if current > total {
		current = total
	}
	numbers := make(map[int]struct{}, 7)
	add := func(number int) {
		if number >= 1 && number <= total {
			numbers[number] = struct{}{}
		}
	}
	if total <= 7 {
		for number := 1; number <= total; number++ {
			add(number)
		}
	} else {
		add(1)
		add(total)
		switch {
		case current <= 4:
			for number := 2; number <= 6; number++ {
				add(number)
			}
		case current >= total-3:
			for number := total - 5; number < total; number++ {
				add(number)
			}
		default:
			for number := current - 2; number <= current+2; number++ {
				add(number)
			}
		}
	}
	ordered := make([]int, 0, len(numbers))
	for number := range numbers {
		ordered = append(ordered, number)
	}
	sort.Ints(ordered)
	result := make([]paginationPage, 0, len(ordered)+2)
	previous := 0
	for _, number := range ordered {
		if previous > 0 && number-previous > 1 {
			result = append(result, paginationPage{Gap: true})
		}
		result = append(result, paginationPage{Number: number, URL: paginationURL(path, query, number), Current: number == current})
		previous = number
	}
	return result
}

func paginationURL(path string, query url.Values, page int) string {
	values := make(url.Values, len(query)+1)
	for key, entries := range query {
		if key != "page" {
			values[key] = append([]string(nil), entries...)
		}
	}
	values.Set("page", strconv.Itoa(page))
	return path + "?" + values.Encode()
}
