Feature: Despatch advice
  ADR 0019: after the departure, one advice per receiver that requires one.

  Background:
    Given site "SITE-1" runs the "16:00" cutoff shipped "STDOUT-2DAY"
    And dock zone "DOCK-D" and staging lane "STG-D04-A" exist at site "SITE-1"
    And appointment "appt-2211" is booked at door "D04" for the "16:00" cutoff
    And the shipper's GS1 company prefix is "4012345"
    And receiver "4012345000009" requires a despatch advice
    And receiver "4000001000005" requires a despatch advice

  Scenario: one advice per receiver, with valid SSCCs
    Given package "pkg-1" of order "ord-1" is manifested with 2 units of "sku-1"
    And package "pkg-2" of order "ord-2" is manifested with 1 units of "sku-2"
    And order "ord-1" ships to receiver "4012345000009"
    And order "ord-2" ships to receiver "4000001000005"
    And package "pkg-1" is assigned an SSCC
    And package "pkg-2" is assigned an SSCC
    When the load ships
    Then exactly 2 "DespatchAdviceIssued" events were published
    And every advised shipping unit has an SSCC with a valid check digit
    When the same departure is re-delivered
    Then exactly 2 "DespatchAdviceIssued" events were published

  Scenario: a missing SSCC leaves the advice incomplete until it is completed
    Given package "pkg-1" of order "ord-1" is manifested with 2 units of "sku-1"
    And order "ord-1" ships to receiver "4012345000009"
    When the load ships
    Then the load is "SHIP_CONFIRMED"
    And exactly 0 "DespatchAdviceIssued" events were published
    And the advice of receiver "4012345000009" is "INCOMPLETE" missing "NO_SSCC"
    When package "pkg-1" is assigned an SSCC
    And the load's despatch advices are completed
    Then exactly 1 "DespatchAdviceIssued" event was published
    And the advice of receiver "4012345000009" is "ISSUED"

  Scenario: the order's receiver is frozen once it shipped
    Given package "pkg-1" of order "ord-1" is manifested with 2 units of "sku-1"
    When the load ships
    And order "ord-1" ships to receiver "4012345000009" over REST
    Then the answer is 409 "shipping-instructions-frozen"

  Scenario: a legacy package of an order without an instruction changes nothing
    Given package "pkg-1" of order "ord-1" is manifested on the load
    And package "pkg-1" loads through door "D04"
    When the load ships
    Then exactly 1 "ShipmentConfirmed" event was published
    And exactly 1 "BillOfLadingIssued" event was published
    And exactly 0 "DespatchAdviceIssued" events were published
