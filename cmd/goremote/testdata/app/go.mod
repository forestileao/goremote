module example.test/app

go 1.26.0

require (
	example.test/dependency v0.0.0
	goremote v0.0.0
)

replace example.test/dependency => ./dependency
