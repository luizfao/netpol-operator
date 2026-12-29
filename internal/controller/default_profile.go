/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/profile"
)

const (
	// defaultProfileMarker é o ConfigMap que diz que o perfil padrão já foi criado uma vez. As
	// permissões estão em config/rbac/leader_election_role.yaml, só no namespace do operador.
	defaultProfileMarker = "netpol-operator-default-profile"
	defaultProfileRetry  = time.Minute
)

// DefaultProfile cria o perfil padrão uma única vez por instalação. Depois disso ele é de quem
// administra o cluster: o operador não o altera nem o recria, mesmo em uma atualização.
type DefaultProfile struct {
	Client client.Client
	// Reader não usa cache, para o operador não precisar observar ConfigMaps.
	Reader    client.Reader
	Namespace string
	Audit     audit.Recorder
}

// Start tenta até conseguir. Uma falha aqui não impede o operador de cuidar dos outros perfis.
func (d *DefaultProfile) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("default-profile")
	_ = wait.PollUntilContextCancel(ctx, defaultProfileRetry, true, func(ctx context.Context) (bool, error) {
		if err := d.ensure(ctx); err != nil {
			log.Error(err, "não foi possível criar o perfil padrão; nova tentativa em breve")
			return false, nil
		}
		return true, nil
	})
	return nil
}

// NeedLeaderElection evita que duas réplicas o criem ao mesmo tempo.
func (d *DefaultProfile) NeedLeaderElection() bool { return true }

// ensure cria o perfil antes da marca: se parar no meio, a próxima tentativa encontra o perfil
// pronto e só grava a marca.
func (d *DefaultProfile) ensure(ctx context.Context) error {
	marker := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: d.Namespace, Name: defaultProfileMarker}}
	if err := d.Reader.Get(ctx, client.ObjectKeyFromObject(marker), marker); !apierrors.IsNotFound(err) {
		return err // já foi criado, ou não deu para saber
	}
	p, err := profile.Default()
	if err != nil {
		return err
	}
	err = d.Client.Create(ctx, p)
	switch {
	case err == nil:
		e := audit.Change(audit.SourceOperator, nil, p)
		e.Actor.User, e.Profile, e.Message = profile.ManagerName, p.Name, "perfil padrão da instalação"
		d.Audit.Record(ctx, e)
	case !apierrors.IsAlreadyExists(err): // um perfil com esse nome é de quem o criou e fica como está
		return fmt.Errorf("criar o perfil %s: %w", p.Name, err)
	}
	marker.Labels = map[string]string{profile.LabelManagedBy: profile.ManagerName}
	marker.Data = map[string]string{"profile": p.Name}
	return client.IgnoreAlreadyExists(d.Client.Create(ctx, marker))
}
