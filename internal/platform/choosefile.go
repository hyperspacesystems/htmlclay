package platform

// ChooseFile asks the person for one Hyperclay Desktop document (.htmlclay, .html or
// .htm). dir is where the picker starts; empty leaves it to the OS. ok is false
// when they cancelled.
func ChooseFile(title, dir string) (path string, ok bool, err error) { return chooseFile(title, dir) }
