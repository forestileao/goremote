package dependency

func External() {}

func Identity[T any](value T) T { return value }
