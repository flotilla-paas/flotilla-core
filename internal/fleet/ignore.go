package fleet

func ignoreErr(error) {}

func ignoreRead(_ int, err error) {
	ignoreErr(err)
}
