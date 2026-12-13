/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

export const businessErrors: Record<string, { http: number; key: string }> = {
  invalid_model_setup: {
    http: 400,
    key: 'Check the model setup and try saving again.',
  },
  invalid_model_name: {
    http: 422,
    key: 'Use 1–128 characters with no control characters or surrounding spaces.',
  },
  invalid_model_changes: {
    http: 422,
    key: 'Check which model details you want to change.',
  },
  invalid_pricing_fields: {
    http: 422,
    key: 'Check the pricing method and the values you entered.',
  },
  pricing_unrepresentable: {
    http: 422,
    key: 'This value cannot be saved reliably at the current precision.',
  },
  zero_confirmation_required: {
    http: 422,
    key: 'Confirm the change to or from a zero base price.',
  },
  pricing_advanced_only: {
    http: 422,
    key: 'This price uses other rules. Review them in bulk pricing.',
  },
  model_not_found: {
    http: 404,
    key: 'The original record was not found. Refresh the model list.',
  },
  model_exists: {
    http: 409,
    key: 'A model with this name already exists. Review the existing record.',
  },
  model_ambiguous: {
    http: 409,
    key: 'Several records share this model name. Check them before continuing.',
  },
  model_changed: {
    http: 409,
    key: 'The model details have changed. Review the latest record.',
  },
  pricing_exists: {
    http: 409,
    key: 'Pricing already exists for this name. Review it first.',
  },
  pricing_changed: {
    http: 409,
    key: 'Pricing or billing rules have changed. Your draft is still here.',
  },
  pricing_unit_changed: {
    http: 409,
    key: 'The billing unit has changed. Check the amounts again.',
  },
  setup_write_conflict: {
    http: 409,
    key: 'Another update prevented this save. Review the latest record.',
  },
  pricing_unavailable: {
    http: 503,
    key: 'Pricing could not be verified. Nothing was saved.',
  },
  setup_not_committed: {
    http: 500,
    key: 'Nothing was saved. Your draft is still here.',
  },
  setup_commit_unknown: {
    http: 500,
    key: 'We could not confirm the save. Check the current record first.',
  },
}
export const reasons: Record<string, string> = {
  pricing_exists: 'Pricing is already set for this name.',
  supplemental_or_partial: 'This price has extra components or is incomplete.',
  advanced_or_mixed: 'Multiple pricing rules may apply.',
  inherited_or_shared: 'This model uses shared pricing.',
  implicit_completion: 'A rule determines the output price.',
  zero_ratio_or_unsupported:
    'The current ratios require advanced pricing controls.',
  unit_unknown: 'The billing unit needs verification.',
  source_unknown: 'The pricing source needs verification.',
  model_exists: 'A model record already uses this name.',
  model_ambiguous: 'More than one model record uses this name.',
}
