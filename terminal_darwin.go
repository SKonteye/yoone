package main

import "golang.org/x/sys/unix"

const getTerm, setTerm = unix.TIOCGETA, unix.TIOCSETA
