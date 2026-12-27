Feature: Pallet build plan
  ADR 0020: an advisory, recomputable plan over a load's case packages, off
  until the site has a pallet policy. It never gates the dock.

  Background:
    Given site "SITE-1" runs the "16:00" cutoff shipped "STDOUT-2DAY"
    And dock zone "DOCK-D" and staging lane "STG-D04-A" exist at site "SITE-1"
    And appointment "appt-2211" is booked at door "D04" for the "16:00" cutoff

  Scenario: twelve one-case orders build two pallets of six, heavy below
    Given the pallet policy of "SITE-1" holds six cases
    And case "10000000000007" of "sku-1" carries 40000 g on top
    And 12 one-case packages of "10000000000007" are manifested, 1 to 12 kg
    When the pallet plan is built
    Then the plan has 2 pallets of 6 and 6 packages
    And every pallet lists its packages heaviest first from the bottom
    And exactly 1 "PalletBuildPlanned" event was published

  Scenario: typed stops never share a pallet and the last stop loads first
    Given the pallet policy of "SITE-1" holds six cases
    And case "10000000000007" of "sku-1" carries 40000 g on top
    And 4 one-case packages of "10000000000007" are manifested, 1 to 4 kg
    And the orders of packages 1 and 2 ship at stop 1
    And the orders of packages 3 and 4 ship at stop 2
    When the pallet plan is built
    Then pallet 1 is stop 2 with "pkg-4,pkg-3"
    And pallet 2 is stop 1 with "pkg-2,pkg-1"

  Scenario: cartons without dimensions are listed unplaced
    Given the pallet policy of "SITE-1" holds six cases
    And package "pkg-1" of order "ord-1" is manifested on the load
    And package "pkg-2" of order "ord-2" is manifested on the load
    When the pallet plan is built
    Then the plan has 0 pallets
    And package "pkg-1" is unplaced because "NO_DIMENSIONS"
    And package "pkg-2" is unplaced because "NO_DIMENSIONS"

  Scenario: incompatible hazard classes and temperature classes are separated
    Given the pallet policy of "SITE-1" holds six cases
    And case "10000000000007" of "sku-ox" is "Ambient" with hazard class 5
    And case "20000000000004" of "sku-fl" is "Ambient" with hazard class 3
    And case "30000000000001" of "sku-ice" is "Frozen" with hazard class 0
    And one one-case package of each of those cases is manifested
    When the pallet plan is built
    Then the plan has 3 pallets
    And no pallet holds more than one package

  Scenario: a later package makes the plan stale and changes nothing on the dock
    Given the pallet policy of "SITE-1" holds six cases
    And case "10000000000007" of "sku-1" carries 0 g on top
    And 2 one-case packages of "10000000000007" are manifested, 1 to 2 kg
    When the pallet plan is built
    Then the latest pallet plan is not stale
    And package "pkg-9" of order "ord-9" is manifested on the load
    And the latest pallet plan is stale

  Scenario: a site without a policy plans nothing and ships as before
    Given package "pkg-1" of order "ord-1" is manifested on the load
    When the pallet plan is requested
    Then the answer is 409 "pallet-policy-not-configured"
    And exactly 0 "PalletBuildPlanned" events were published
    When the load ships
    Then exactly 1 "ShipmentConfirmed" event was published
    And exactly 1 "BillOfLadingIssued" event was published
