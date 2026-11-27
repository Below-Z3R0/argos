package main

import (
	"errors"
	"flag"
	"fmt"

	"github.com/Below-Z3R0/argos/internal/doctor"
)

// cmdDoctor prints the report of internal/doctor. The probes live in the
// package: this command only decides how a result looks.
func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	mem := fs.Bool("mem", false, "memoria por componente: proceso, modelos y contenedores")
	asJSON := fs.Bool("json", false, "salida JSON (con --mem)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, cfgPath, err := loadConfig()
	if err != nil {
		return err
	}
	if *mem {
		return cmdDoctorMem(cfg, *asJSON)
	}
	fmt.Printf("%-8s %s\n", "config", cfgPath)

	ok := true
	for _, c := range doctor.Run(cfg) {
		symbol := "·"
		switch c.Status {
		case doctor.OK:
			symbol = "✓"
		case doctor.Fail:
			symbol = "✗"
			ok = false
		}
		fmt.Printf("%-8s %s %s\n", c.Label, symbol, c.Text)
	}
	return finish(ok)
}

func finish(ok bool) error {
	if !ok {
		return errors.New("doctor encontró problemas")
	}
	fmt.Println("\ntodo en orden")
	return nil
}
