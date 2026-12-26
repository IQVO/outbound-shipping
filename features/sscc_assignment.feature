Feature: Shipping-unit identity (SSCC)
  ADR 0019: one SSCC per package from the shipper's GS1 company prefix, which
  has no default.

  Background:
    Given site "SITE-1" runs the "16:00" cutoff shipped "STDOUT-2DAY"
    And dock zone "DOCK-D" and staging lane "STG-D04-A" exist at site "SITE-1"
    And appointment "appt-2211" is booked at door "D04" for the "16:00" cutoff

  Scenario: a package gets one SSCC and keeps it
    Given the shipper's GS1 company prefix is "4012345"
    And package "pkg-1" of order "ord-1" is manifested with 2 units of "sku-1"
    When package "pkg-1" is assigned an SSCC
    And package "pkg-1" is assigned an SSCC
    Then every assignment returned the same SSCC with a valid check digit and extension digit 1

  Scenario: without a prefix the assignment is refused and the load still ships
    Given package "pkg-1" of order "ord-1" is manifested with 2 units of "sku-1"
    When package "pkg-1" is assigned an SSCC
    Then the answer is 409 "sscc-prefix-not-configured"
    When the load ships
    Then the load is "SHIP_CONFIRMED"
    And exactly 1 "ShipmentConfirmed" event was published

  Scenario: the close gate refuses an unlabelled unit of a receiver that needs an advice
    Given the shipper's GS1 company prefix is "4012345"
    And the SSCC close gate is on
    And receiver "4012345000009" requires a despatch advice
    And package "pkg-1" of order "ord-1" is manifested with 2 units of "sku-1"
    And order "ord-1" ships to receiver "4012345000009"
    And package "pkg-1" loads through door "D04"
    When the supervisor closes the load over REST
    Then the answer is 409 "shipping-unit-label-missing"
    When package "pkg-1" is assigned an SSCC
    And the supervisor closes the load over REST
    Then the load is "CLOSED"
