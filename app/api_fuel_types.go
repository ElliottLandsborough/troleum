// GET /api/fuel-types: every fuel type currently in the price data.
package main

import "net/http"

type fuelTypesResponse struct {
	Code int      `json:"code"`
	Data []string `json:"data,omitempty"`
}

func fuelTypesAPIHandler(w http.ResponseWriter, r *http.Request) {
	fuelTypes := getCachedFuelTypes()

	response := fuelTypesResponse{
		Code: 200,
		Data: fuelTypes,
	}

	if err := writeJSON(w, response); err != nil {
		http.Error(w, "Failed to encode fuel types data", http.StatusInternalServerError)
		return
	}
}
