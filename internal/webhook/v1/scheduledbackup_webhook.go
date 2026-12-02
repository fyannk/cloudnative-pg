/*
Copyright © contributors to CloudNativePG, established as
CloudNativePG a Series of LF Projects, LLC.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

SPDX-License-Identifier: Apache-2.0
*/

package v1

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudnative-pg/machinery/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	"github.com/cloudnative-pg/cloudnative-pg/internal/webhook/guard"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/metadatarules"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
)

// scheduledBackupLog is for logging in this package.
var scheduledBackupLog = log.WithName("scheduledbackup-resource").WithValues("version", "v1")

// SetupScheduledBackupWebhookWithManager registers the webhook for ScheduledBackup in the manager.
func SetupScheduledBackupWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &apiv1.ScheduledBackup{}).
		WithValidator(&ScheduledBackupCustomValidator{}).
		WithDefaulter(&ScheduledBackupCustomDefaulter{}).
		Complete()
}

// NewScheduledBackupAdmissionGuard creates a guard to protect a reconciliation loop.
func NewScheduledBackupAdmissionGuard() *guard.Admission[*apiv1.ScheduledBackup] {
	return &guard.Admission[*apiv1.ScheduledBackup]{
		Defaulter: &ScheduledBackupCustomDefaulter{},
		Validator: newBypassableValidator[*apiv1.ScheduledBackup](
			&ScheduledBackupCustomValidator{ExistingObjects: true}),
	}
}

// +kubebuilder:webhook:webhookVersions={v1},admissionReviewVersions={v1},path=/mutate-postgresql-cnpg-io-v1-scheduledbackup,mutating=true,failurePolicy=fail,groups=postgresql.cnpg.io,resources=scheduledbackups,verbs=create;update,versions=v1,name=mscheduledbackup.cnpg.io,sideEffects=None

// ScheduledBackupCustomDefaulter struct is responsible for setting default values on the custom resource of the
// Kind ScheduledBackup when those are created or updated.
type ScheduledBackupCustomDefaulter struct{}

// Default implements webhook.CustomDefaulter so a webhook will be registered for the Kind ScheduledBackup.
func (d *ScheduledBackupCustomDefaulter) Default(_ context.Context, scheduledBackup *apiv1.ScheduledBackup) error {
	scheduledBackupLog.Debug("Defaulting for ScheduledBackup",
		"name", scheduledBackup.GetName(), "namespace", scheduledBackup.GetNamespace())

	// TODO(user): fill in your defaulting logic.

	return nil
}

// TODO(user): change verbs to "verbs=create;update;delete" if you want to enable deletion validation.
// NOTE: The 'path' attribute must follow a specific pattern and should not be modified directly here.
// Modifying the path for an invalid path can cause API server errors; failing to locate the webhook.
// +kubebuilder:webhook:webhookVersions={v1},admissionReviewVersions={v1},verbs=create;update,path=/validate-postgresql-cnpg-io-v1-scheduledbackup,mutating=false,failurePolicy=fail,groups=postgresql.cnpg.io,resources=scheduledbackups,versions=v1,name=vscheduledbackup.cnpg.io,sideEffects=None

// ScheduledBackupCustomValidator struct is responsible for validating the ScheduledBackup resource
// when it is created, updated, or deleted.
type ScheduledBackupCustomValidator struct {
	// ExistingObjects is set when the validator runs on objects that already
	// exist, from the admission guard of the reconciler: the rules that only
	// apply to a creation are then skipped.
	ExistingObjects bool
}

// ValidateCreate implements webhook.CustomValidator so a webhook will be registered for the type ScheduledBackup.
func (v *ScheduledBackupCustomValidator) ValidateCreate(
	_ context.Context,
	scheduledBackup *apiv1.ScheduledBackup,
) (admission.Warnings, error) {
	scheduledBackupLog.Info("Validation for ScheduledBackup upon creation",
		"name", scheduledBackup.GetName(), "namespace", scheduledBackup.GetNamespace())

	warnings, allErrs := v.validate(scheduledBackup, !v.ExistingObjects)
	if v.ExistingObjects {
		// A stored ScheduledBackup, validated by the admission guard: unchanged
		var methodWarnings admission.Warnings
		allErrs, methodWarnings = volumeSnapshotMethodOnUpdate(
			allErrs, scheduledBackup.Spec.Method, scheduledBackup.Spec.Method)
		warnings = append(warnings, methodWarnings...)
	}
	if len(allErrs) == 0 {
		return warnings, nil
	}

	return warnings, apierrors.NewInvalid(
		schema.GroupKind{Group: apiv1.SchemeGroupVersion.Group, Kind: "ScheduledBackup"},
		scheduledBackup.Name, allErrs)
}

// ValidateUpdate implements webhook.CustomValidator so a webhook will be registered for the type ScheduledBackup.
func (v *ScheduledBackupCustomValidator) ValidateUpdate(
	_ context.Context,
	oldScheduledBackup *apiv1.ScheduledBackup, scheduledBackup *apiv1.ScheduledBackup,
) (admission.Warnings, error) {
	scheduledBackupLog.Info("Validation for ScheduledBackup upon update",
		"name", scheduledBackup.GetName(), "namespace", scheduledBackup.GetNamespace())

	warnings, allErrs := v.validate(scheduledBackup, false)
	allErrs, methodWarnings := volumeSnapshotMethodOnUpdate(
		allErrs, scheduledBackup.Spec.Method, oldScheduledBackup.Spec.Method)
	warnings = append(warnings, methodWarnings...)
	if len(allErrs) == 0 {
		return warnings, nil
	}

	return warnings, apierrors.NewInvalid(
		schema.GroupKind{Group: apiv1.SchemeGroupVersion.Group, Kind: "ScheduledBackup"},
		scheduledBackup.Name, allErrs)
}

// ValidateDelete implements webhook.CustomValidator so a webhook will be registered for the type ScheduledBackup.
func (v *ScheduledBackupCustomValidator) ValidateDelete(
	_ context.Context,
	scheduledBackup *apiv1.ScheduledBackup,
) (admission.Warnings, error) {
	scheduledBackupLog.Info("Validation for ScheduledBackup upon deletion",
		"name", scheduledBackup.GetName(), "namespace", scheduledBackup.GetNamespace())

	// TODO(user): fill in your validation logic upon object deletion.

	return nil, nil
}

// validate checks a ScheduledBackup. creating tells whether the object is
// being created, which is stricter than an update for the schedule format.
func (v *ScheduledBackupCustomValidator) validate(
	r *apiv1.ScheduledBackup,
	creating bool,
) (admission.Warnings, field.ErrorList) {
	var result field.ErrorList
	var warnings admission.Warnings

	format := configuration.Current.GetScheduledBackupCronFormat()
	_, fiveField, err := utils.ParseCronSchedule(r.GetSchedule(), format)
	switch {
	case err != nil:
		result = append(result,
			field.Invalid(
				field.NewPath("spec", "schedule"),
				r.Spec.Schedule, err.Error()))
	case fiveField && format == utils.CronFormatStandard:
		// the standard cron format, read as written: nothing to say
	case fiveField && format == utils.CronFormatSecondsStrict && creating:
		// a five-field schedule is read with the seconds field first:
		// existing objects are kept editable under "seconds-strict", only
		// their creation is rejected
		result = append(result,
			field.Invalid(
				field.NewPath("spec", "schedule"),
				r.Spec.Schedule,
				fmt.Sprintf("a five-field schedule is read with the seconds field first; "+
					"use the six-field form %q",
					utils.SixFieldSchedule(r.Spec.Schedule))))
	case format != utils.CronFormatStandard && len(strings.Fields(r.Spec.Schedule)) != 6:
		// the warning of the upstream operator, for any schedule that has not
		// six fields: a five-field one, and also a descriptor such as @daily
		warnings = append(
			warnings,
			"Schedule parameter may not have the right number of arguments "+
				"(usually six arguments are needed)",
		)
	}

	result = append(result, volumeSnapshotMethodErrors(r.Spec.Method)...)

	if r.Spec.Method == apiv1.BackupMethodBarmanObjectStore && r.Spec.Online != nil {
		result = append(result, field.Invalid(
			field.NewPath("spec", "online"),
			r.Spec.Online,
			"Online parameter can be specified only if the method is volumeSnapshot",
		))
	}

	if r.Spec.Method == apiv1.BackupMethodBarmanObjectStore && r.Spec.OnlineConfiguration != nil {
		result = append(result, field.Invalid(
			field.NewPath("spec", "onlineConfiguration"),
			r.Spec.OnlineConfiguration,
			"OnlineConfiguration parameter can be specified only if the method is volumeSnapshot",
		))
	}

	metadataErrs, metadataWarnings := validateMetadataPropagation(r.Spec.MetadataPropagation,
		apiv1.ScheduledBackupMetadataTargets)
	result = append(result, metadataErrs...)
	warnings = append(warnings, metadataWarnings...)
	warnings = append(warnings, getReplacedByMandatoryWarnings(metadatarules.ScheduledBackupResource,
		apiv1.ScheduledBackupMetadataTargets,
		r.GetScheduledBackupLabelsFor, r.GetScheduledBackupAnnotationsFor)...)
	warnings = append(warnings, getInTreeBarmanMethodWarnings(r.Spec.Method)...)

	return warnings, result
}
