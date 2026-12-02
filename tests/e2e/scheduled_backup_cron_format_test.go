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

package e2e

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/tests"
	"github.com/cloudnative-pg/cloudnative-pg/tests/utils/operator"
	"github.com/cloudnative-pg/cloudnative-pg/tests/utils/run"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// SCHEDULED_BACKUP_CRON_FORMAT tells how a five-field schedule is read, see
// "Cron Schedule" in docs/src/backup.md and "Available options" in
// docs/src/operator_conf.md.
//
// No schedule used here comes due near a run, whatever the clock: the ones
// scheduled are due on the 29th of February, the others are suspended. The
// scheduled backups name a Cluster that does not exist: no backup is ever
// taken.
var _ = Describe("ScheduledBackup cron format", Serial, Ordered,
	Label(tests.LabelDisruptive, tests.LabelBackupRestore), func() {
		const (
			namespacePrefix = "scheduled-backup-cron-format"
			level           = tests.Medium

			// read with the seconds field first: the 29th of February at
			// 00:00:00; not a valid standard schedule, with a day 0
			secondsSchedule = "0 0 0 29 2"
			// read as standard cron: the 29th of February at 00:00; not
			// valid with the seconds field first, with an hour 29
			standardSchedule = "0 0 29 2 *"

			fieldCountWarning = "Schedule parameter may not have the right number of arguments"
			fieldCountReason  = "ScheduleFieldCount"
		)

		var namespace string

		BeforeEach(func() {
			if testLevelEnv.Depth < int(level) {
				Skip("Test depth is lower than the amount requested for this test")
			}
		})

		BeforeAll(func() {
			if testLevelEnv.Depth < int(level) {
				Skip("Test depth is lower than the amount requested for this test")
			}

			DeferCleanup(cronFormatSaveOperatorConfiguration())

			var err error
			namespace, err = env.CreateUniqueTestNamespace(env.Ctx, env.Client, namespacePrefix)
			Expect(err).ToNot(HaveOccurred())
		})

		scheduledBackup := func(name, schedule string) *apiv1.ScheduledBackup {
			return &apiv1.ScheduledBackup{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
				Spec: apiv1.ScheduledBackupSpec{
					Schedule: schedule,
					Cluster:  apiv1.LocalObjectReference{Name: "no-such-cluster"},
					Suspend:  new(true),
				},
			}
		}

		// kubectlCreate creates a ScheduledBackup as a user does, and
		// returns what kubectl prints on its standard error, where the
		// admission warnings are shown
		kubectlCreate := func(name, schedule string, suspend bool) (string, error) {
			manifest := fmt.Sprintf(`apiVersion: postgresql.cnpg.io/v1
kind: ScheduledBackup
metadata:
  name: %s
spec:
  schedule: %q
  suspend: %t
  cluster:
    name: no-such-cluster
`, name, schedule, suspend)
			path := filepath.Join(GinkgoT().TempDir(), name+".yaml")
			Expect(os.WriteFile(path, []byte(manifest), 0o600)).To(Succeed())

			_, stderr, err := run.Unchecked(fmt.Sprintf("kubectl create -n %v -f %v", namespace, path))
			return stderr, err
		}

		// firstScheduleTime returns when the first backup of a ScheduledBackup
		// is due. Its status only holds a next schedule time once a backup
		// has been created: before that, the time is in the BackupSchedule
		// event the ScheduleFieldCount one refers to.
		firstScheduleTime := func(name string) time.Time {
			GinkgoHelper()
			const prefix = "Scheduled first backup by "
			var first time.Time
			Eventually(func(g Gomega) {
				events, err := cronFormatEventsOf(namespace, "ScheduledBackup", name, "BackupSchedule")
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(events).To(HaveLen(1))
				message := events[0].Message
				g.Expect(message).To(HavePrefix(prefix))
				// the time is printed as "2006-01-02 15:04:05 +0000 UTC"
				fields := strings.Fields(strings.TrimPrefix(message, prefix))
				g.Expect(len(fields)).To(BeNumerically(">=", 3), message)
				first, err = time.Parse("2006-01-02 15:04:05 -0700", strings.Join(fields[:3], " "))
				g.Expect(err).ToNot(HaveOccurred())
			}, 120).Should(Succeed())
			return first.UTC()
		}

		It("reads a five-field schedule with the seconds first by default, and warns about it", func() {
			const name = "five-fields-seconds"

			By("showing an admission warning", func() {
				stderr, err := kubectlCreate(name, secondsSchedule, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(stderr).To(ContainSubstring(fieldCountWarning))
			})

			By("recording a ScheduleFieldCount Warning event on the ScheduledBackup", func() {
				Eventually(func(g Gomega) {
					events, err := cronFormatEventsOf(namespace, "ScheduledBackup", name, fieldCountReason)
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(events).ToNot(BeEmpty())
					g.Expect(events[0].Type).To(Equal(corev1.EventTypeWarning))
					g.Expect(events[0].Message).To(ContainSubstring(secondsSchedule))
				}, 120).Should(Succeed())
			})

			By("scheduling the next backup the 29th of February at 00:00:00", func() {
				next := firstScheduleTime(name)
				Expect(next.Month()).To(Equal(time.February), next.String())
				Expect(next.Day()).To(Equal(29), next.String())
				Expect(next.Hour()).To(Equal(0), next.String())
				Expect(next.Minute()).To(Equal(0), next.String())
				Expect(next.Second()).To(Equal(0), next.String())
			})

			By("warning about a schedule descriptor too, as without the setting", func() {
				stderr, err := kubectlCreate("descriptor", "@yearly", true)
				Expect(err).ToNot(HaveOccurred())
				Expect(stderr).To(ContainSubstring(fieldCountWarning))
			})
		})

		It("reads a five-field schedule as standard cron with the standard format", func() {
			const name = "five-fields-standard"

			cronFormatSetOperatorConfiguration(map[string]string{"SCHEDULED_BACKUP_CRON_FORMAT": "standard"})

			By("creating the ScheduledBackup without a warning", func() {
				stderr, err := kubectlCreate(name, standardSchedule, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(stderr).ToNot(ContainSubstring(fieldCountWarning))
			})

			By("scheduling the next backup the 29th of February at 00:00", func() {
				next := firstScheduleTime(name)
				Expect(next.Month()).To(Equal(time.February), next.String())
				Expect(next.Day()).To(Equal(29), next.String())
				Expect(next.Hour()).To(Equal(0), next.String())
				Expect(next.Minute()).To(Equal(0), next.String())
			})

			By("recording no ScheduleFieldCount event", func() {
				events, err := cronFormatEventsOf(namespace, "ScheduledBackup", name, fieldCountReason)
				Expect(err).ToNot(HaveOccurred())
				Expect(events).To(BeEmpty())
			})
		})

		It("refuses the creation of a five-field schedule with the seconds-strict format", func() {
			cronFormatSetOperatorConfiguration(map[string]string{"SCHEDULED_BACKUP_CRON_FORMAT": "seconds-strict"})

			By("refusing a five-field schedule, with its six-field equivalent in the message", func() {
				err := env.Client.Create(env.Ctx, scheduledBackup("five-fields-strict", "*/5 * * * *"))
				Expect(apierrors.IsInvalid(err)).To(BeTrue(), "%v", err)
				Expect(err.Error()).To(ContainSubstring("spec.schedule"))
				Expect(err.Error()).To(ContainSubstring(`"0 */5 * * * *"`))
			})

			By("accepting a six-field schedule", func() {
				Expect(env.Client.Create(env.Ctx, scheduledBackup("six-fields-strict", "0 0 0 1 1 *"))).To(Succeed())
			})

			By("still accepting the update of an existing five-field schedule", func() {
				err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
					current := &apiv1.ScheduledBackup{}
					if err := env.Client.Get(env.Ctx,
						ctrlclient.ObjectKey{Namespace: namespace, Name: "five-fields-seconds"}, current); err != nil {
						return err
					}
					Expect(current.Spec.Schedule).To(Equal(secondsSchedule))
					current.Spec.Suspend = new(true)
					return env.Client.Update(env.Ctx, current)
				})
				Expect(err).ToNot(HaveOccurred())
			})
		})
	})

const (
	// cronFormatOperatorConfigMapName is the name of the ConfigMap the
	// operator reads its configuration from when it starts
	cronFormatOperatorConfigMapName = "cnpg-controller-manager-config"

	// cronFormatOperatorReloadTimeout is the time, in seconds, given to the
	// operator to be ready again after a restart
	cronFormatOperatorReloadTimeout = 180
)

// cronFormatSaveOperatorConfiguration records the operator ConfigMap, or its
// absence, and returns the function putting it back and restarting the
// operator. It is registered with DeferCleanup before the first change.
func cronFormatSaveOperatorConfiguration() func() {
	GinkgoHelper()

	operatorNamespace, err := operator.NamespaceName(env.Ctx, env.Client)
	Expect(err).ToNot(HaveOccurred())

	key := ctrlclient.ObjectKey{Namespace: operatorNamespace, Name: cronFormatOperatorConfigMapName}
	initial := &corev1.ConfigMap{}
	err = env.Client.Get(env.Ctx, key, initial)
	existed := !apierrors.IsNotFound(err)
	if existed {
		Expect(err).ToNot(HaveOccurred())
	}

	return func() {
		GinkgoHelper()

		err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
			current := &corev1.ConfigMap{}
			err := env.Client.Get(env.Ctx, key, current)
			switch {
			case apierrors.IsNotFound(err) && !existed:
				return nil
			case apierrors.IsNotFound(err):
				return env.Client.Create(env.Ctx, &corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Namespace:   key.Namespace,
						Name:        key.Name,
						Labels:      initial.Labels,
						Annotations: initial.Annotations,
					},
					Data: initial.Data,
				})
			case err != nil:
				return err
			case !existed:
				return env.Client.Delete(env.Ctx, current)
			}
			current.Data = initial.Data
			return env.Client.Update(env.Ctx, current)
		})
		Expect(err).ToNot(HaveOccurred())

		Expect(operator.ReloadDeployment(env.Ctx, env.Client, cronFormatOperatorReloadTimeout)).To(Succeed())
	}
}

// cronFormatSetOperatorConfiguration sets the given settings in the operator
// ConfigMap, creating it when missing and leaving its other settings as
// they are, then restarts the operator, which reads it when it starts.
func cronFormatSetOperatorConfiguration(settings map[string]string) {
	GinkgoHelper()

	operatorNamespace, err := operator.NamespaceName(env.Ctx, env.Client)
	Expect(err).ToNot(HaveOccurred())

	key := ctrlclient.ObjectKey{Namespace: operatorNamespace, Name: cronFormatOperatorConfigMapName}
	err = retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		configMap := &corev1.ConfigMap{}
		err := env.Client.Get(env.Ctx, key, configMap)
		if apierrors.IsNotFound(err) {
			return env.Client.Create(env.Ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
				Data:       settings,
			})
		}
		if err != nil {
			return err
		}
		if configMap.Data == nil {
			configMap.Data = map[string]string{}
		}
		maps.Copy(configMap.Data, settings)
		return env.Client.Update(env.Ctx, configMap)
	})
	Expect(err).ToNot(HaveOccurred())

	Expect(operator.ReloadDeployment(env.Ctx, env.Client, cronFormatOperatorReloadTimeout)).To(Succeed())
}

// cronFormatEventsOf returns the events of a reason recorded on the named
// object
func cronFormatEventsOf(namespace, objectKind, objectName, reason string) ([]corev1.Event, error) {
	eventList := &corev1.EventList{}
	if err := env.Client.List(env.Ctx, eventList, ctrlclient.InNamespace(namespace)); err != nil {
		return nil, err
	}

	var result []corev1.Event
	for _, event := range eventList.Items {
		if event.InvolvedObject.Kind == objectKind &&
			event.InvolvedObject.Name == objectName &&
			event.Reason == reason {
			result = append(result, event)
		}
	}
	return result, nil
}
