package rutext

// wakeWords are the names the station wakes up to (WakeDetected.wake_word alisa | yandex |
// yasmina), after Fold. Each consumer knows for itself how whisper mangles them.
var wakeWords = [...]string{"алиса", "яндекс", "ясмина"}

// WakeWords are the wake names folded by Fold; a new slice on every call.
func WakeWords() []string { return append([]string(nil), wakeWords[:]...) }
