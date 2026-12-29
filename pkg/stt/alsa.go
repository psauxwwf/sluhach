package stt

/*
#cgo pkg-config: alsa
#include <stdarg.h>
#include <alsa/error.h>

static void silentAlsaErrorHandler(const char *file, int line, const char *function, int err, const char *fmt, ...) {
	(void)file;
	(void)line;
	(void)function;
	(void)err;
	(void)fmt;
}

static void tinyasr_silence_alsa_errors(void) {
	snd_lib_error_set_handler(silentAlsaErrorHandler);
}
*/
import "C"

import "sync"

var silenceAlsaOnce sync.Once

// silenceAlsaErrors makes libasound stop printing harmless warnings to stderr
// while PortAudio probes ALSA device aliases during initialization (for
// example missing surround PCM definitions or unavailable dmix/dsnoop slaves).
func silenceAlsaErrors() {
	silenceAlsaOnce.Do(func() { C.tinyasr_silence_alsa_errors() })
}
