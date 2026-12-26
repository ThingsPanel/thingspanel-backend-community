// Import one verified Community gateway pair via the metadata owner. No credentials in the input.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"encore.app/devicemetadata/offlineupgrade"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	var in offlineupgrade.GatewayImport
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		fmt.Fprintln(os.Stderr, "invalid pair input")
		os.Exit(2)
	}
	db, err := gorm.Open(postgres.Open(""), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		fmt.Fprintln(os.Stderr, "metadata owner unavailable")
		os.Exit(2)
	}
	status, err := offlineupgrade.ApplyGatewayImportPG(context.Background(), db, in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway pair import failed:", err)
		os.Exit(1)
	}
	fmt.Println(status)
}
