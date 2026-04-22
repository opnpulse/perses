// Copyright The Perses Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import { Dispatch, DispatchWithoutAction, ReactElement, useEffect, useState } from 'react';
import {
  Alert,
  Autocomplete,
  Button,
  Chip,
  CircularProgress,
  FormControlLabel,
  MenuItem,
  Stack,
  Switch,
  TextField,
} from '@mui/material';
import type { EphemeralDashboardInfo, ProjectResource } from '@perses-dev/client';
import { Dialog, getResourceDisplayName } from '@perses-dev/components';
import { Controller, FormProvider, SubmitHandler, useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { EphemeralDashboardInfo, FolderResource, ProjectResource } from '@perses-dev/client';
import { DashboardSelector } from '@perses-dev/spec';
import {
  CreateDashboardValidationType,
  CreateEphemeralDashboardValidationType,
  useEphemeralDashboardValidationSchema,
} from '../../validation';
import { generateMetadataName } from '../../utils/metadata';
import { useFolderBasedDashboardList } from '../../model/dashboard-client';
import { useFolderList } from '../../model/folder-client';

interface CreateDashboardProps {
  open: boolean;
  projects: ProjectResource[];
  folders?: FolderResource[];
  hideProjectSelect?: boolean;
  mode?: 'create' | 'duplicate';
  name?: string;
  onClose: DispatchWithoutAction;
  onSuccess?: Dispatch<DashboardSelector | EphemeralDashboardInfo>;
  isEphemeralDashboardEnabled?: boolean;
}

/**
 * Dialog used to create a dashboard.
 * @param props.open Define if the dialog should be opened or not.
 * @param props.projects The projects where the dashboard can be created.
 * @param props.hideProjectSelect Hide the project selection, e.g. when `projects` contains a single project.
 * @param props.defaultProject The project selected by default if it belongs to `projects`, otherwise the first one is.
 * @param props.onClose Provides the function to close itself.
 * @param props.onSuccess Action to perform when user confirmed.
 * @param props.isEphemeralDashboardEnabled Display switch button if ephemeral dashboards are enabled in copy dialog.
 */
export const CreateDashboardDialog = (props: CreateDashboardProps): ReactElement => {
  const { open, projects, folders, hideProjectSelect, mode, name, onClose, onSuccess, isEphemeralDashboardEnabled } =
    props;

  const [isTempCopyChecked, setTempCopyChecked] = useState<boolean>(false);
  const action = mode === 'duplicate' ? 'Duplicate' : 'Create';
  const defaultProjectName =
    (projects.find((project) => project.metadata.name === defaultProject) ?? projects[0])?.metadata.name ?? '';
  const sourceProject = mode === 'duplicate' ? defaultProject : undefined;

  // Disables closing on click out. This is a quick-win solution to make sure the currently-existing form
  // will be reset by the related child DuplicationForm component before closing.
  const handleClickOut = (): void => {
    /* do nothing */
  };

  return (
    <Dialog open={open} onClose={handleClickOut} aria-labelledby="confirm-dialog" fullWidth={true}>
      <Dialog.Header>
        {action} Dashboard{name && ': ' + name}
      </Dialog.Header>

      {isTempCopyChecked ? (
        <EphemeralDashboardDuplicationForm
          {...{ projects: projects, folders, hideProjectSelect, onClose, onSuccess }}
        />
      ) : (
        <DashboardDuplicationForm {...{ projects: projects, folders, hideProjectSelect, onClose, onSuccess }} />
      )}
    </Dialog>
  );
};

interface DuplicationFormProps {
  projects: ProjectResource[];
  folders?: FolderResource[];
  hideProjectSelect?: boolean;
  onClose: DispatchWithoutAction;
  onSuccess?: Dispatch<DashboardSelector | EphemeralDashboardInfo>;
}

function ProjectChangeInfo({ sourceProject }: { sourceProject: string }): ReactElement {
  return (
    <Alert severity="info">
      Datasources and variables defined in the &apos;{sourceProject}&apos; project are not copied: panels relying on
      them may not work in the selected project.
    </Alert>
  );
}

const DashboardDuplicationForm = (props: DuplicationFormProps): ReactElement => {
  const { projects, folders: foldersProp, hideProjectSelect, onClose, onSuccess } = props;

  const dashboardForm = useForm<CreateDashboardValidationType>({
    mode: 'onChange',
    defaultValues: {
      dashboardName: '',
      projectName: projects[0]?.metadata.name ?? '',
      folderName: '',
      tags: [],
    },
  });

  const projectName = dashboardForm.watch('projectName');
  const folderName = dashboardForm.watch('folderName');
  const dashboardName = dashboardForm.watch('dashboardName');

  const { data: fetchedFolders = [] } = useFolderList({ project: projectName });
  const folders = foldersProp ?? fetchedFolders;

  useEffect(() => {
    if (folders.length > 0 && !folderName) {
      dashboardForm.setValue('folderName', folders[0]?.metadata.name ?? '');
    }
  }, [folders, folderName, dashboardForm]);

  const { data: dashboards, isLoading: isDashboardsLoading } = useFolderBasedDashboardList(projectName, folderName);
  const [isFormValid, setIsFormValid] = useState(false);

  useEffect(() => {
    if (!dashboardName) {
      setIsFormValid(false);
      return;
    }

    const exists = dashboards?.some(
      (d) =>
        d.metadata.project.toLowerCase() === projectName.toLowerCase() &&
        d.metadata.name.toLowerCase() === generateMetadataName(dashboardName).toLowerCase()
    );

    if (exists) {
      dashboardForm.setError('dashboardName', {
        type: 'manual',
        message: `Dashboard name '${dashboardName}' already exists in project '${projectName}' and folder '${folderName}'!`,
      });
      setIsFormValid(false);
    } else {
      dashboardForm.clearErrors('dashboardName');
      setIsFormValid(true);
    }
  }, [dashboards, dashboardName, projectName, folderName]);

  const handleProcessDashboardForm: SubmitHandler<CreateDashboardValidationType> = (data) => {
    onClose();
    if (onSuccess) {
      onSuccess({
        project: data.projectName,
        folder: data.folderName,
        dashboard: data.dashboardName,
        tags: data.tags,
      } as DashboardSelector);
    }
  };

  const handleClose = (): void => {
    onClose();
    dashboardForm.reset();
  };

  if (isDashboardsLoading)
    return (
      <Stack
        sx={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center',
          height: '100%',
          width: '100%',
          overflow: 'hidden',
        }}
      >
        <CircularProgress />
      </Stack>
    );

  return (
    <FormProvider {...dashboardForm}>
      <form onSubmit={dashboardForm.handleSubmit(handleProcessDashboardForm)}>
        <Dialog.Content sx={{ width: '100%' }}>
          <Stack gap={1}>
            {!hideProjectSelect && (
              <Controller
                control={dashboardForm.control}
                name="projectName"
                render={({ field, fieldState }) => (
                  <TextField
                    select
                    {...field}
                    required
                    label="Project name"
                    fullWidth
                    error={!!fieldState.error}
                    helperText={fieldState.error?.message}
                  >
                    {projects.map((option) => (
                      <MenuItem key={option.metadata.name} value={option.metadata.name}>
                        {getResourceDisplayName(option)}
                      </MenuItem>
                    ))}
                  </TextField>
                )}
              />
            )}
            <Controller
              control={dashboardForm.control}
              name="dashboardName"
              render={({ field, fieldState }) => (
                <TextField
                  {...field}
                  required
                  margin="dense"
                  label="Dashboard Name"
                  fullWidth
                  error={!!fieldState.error}
                  helperText={fieldState.error?.message}
                />
              )}
            />
            <Controller
              control={dashboardForm.control}
              name="folderName"
              render={({ field, fieldState }) => (
                <TextField
                  select
                  {...field}
                  required
                  label="Folder"
                  fullWidth
                  error={!!fieldState.error}
                  helperText={fieldState.error?.message}
                >
                  {folders.map((option) => (
                    <MenuItem key={option.metadata.name} value={option.metadata.name}>
                      {option.metadata.name}
                    </MenuItem>
                  ))}
                </TextField>
              )}
            />
            <Controller
              control={dashboardForm.control}
              name="tags"
              render={({ field, fieldState }) => (
                <Autocomplete
                  {...field}
                  multiple
                  freeSolo
                  options={[]}
                  value={field.value ?? []}
                  onChange={(_, newValue) =>
                    field.onChange(
                      Array.from(
                        new Set(newValue.map((tag) => tag.trim().toLowerCase()).filter((tag) => tag.length > 0)),
                      ),
                    )
                  }
                  renderTags={(value, getTagProps) =>
                    value.map((option, index) => (
                      <Chip {...getTagProps({ index })} key={option} label={option} size="small" />
                    ))
                  }
                  renderInput={(params) => (
                    <TextField
                      {...params}
                      label="Tags"
                      placeholder="Type a tag and press Enter"
                      error={!!fieldState.error}
                      helperText={fieldState.error?.message}
                      inputProps={{
                        ...params.inputProps,
                        maxLength: 50,
                      }}
                    />
                  )}
                />
              )}
            />
          </Stack>
        </Dialog.Content>
        <Dialog.Actions>
          <Button variant="contained" type="submit" disabled={!isFormValid}>
            Add
          </Button>
          <Button variant="outlined" color="secondary" onClick={handleClose}>
            Cancel
          </Button>
        </Dialog.Actions>
      </form>
    </FormProvider>
  );
};

const EphemeralDashboardDuplicationForm = (props: DuplicationFormProps): ReactElement => {
  const { projects, defaultProjectName, sourceProject, hideProjectSelect, onClose, onSuccess } = props;

  const ephemeralDashboardSchemaValidation = useEphemeralDashboardValidationSchema();

  const ephemeralDashboardForm = useForm<CreateEphemeralDashboardValidationType>({
    resolver: zodResolver(ephemeralDashboardSchemaValidation),
    mode: 'onBlur',
    defaultValues: { dashboardName: '', projectName: defaultProjectName, ttl: '' },
  });
  const projectName = useWatch({ control: ephemeralDashboardForm.control, name: 'projectName' });

  const processEphemeralDashboardForm: SubmitHandler<CreateEphemeralDashboardValidationType> = (data) => {
    onClose();
    if (onSuccess) {
      onSuccess({
        project: data.projectName,
        dashboard: data.dashboardName,
        ttl: data.ttl,
      } as EphemeralDashboardInfo);
    }
  };

  const handleClose = (): void => {
    onClose();
    ephemeralDashboardForm.reset();
  };

  return (
    <FormProvider {...ephemeralDashboardForm}>
      <form onSubmit={ephemeralDashboardForm.handleSubmit(processEphemeralDashboardForm)}>
        <Dialog.Content sx={{ width: '100%' }}>
          <Stack gap={1}>
            {!hideProjectSelect && (
              <Controller
                control={ephemeralDashboardForm.control}
                name="projectName"
                render={({ field, fieldState }) => (
                  <TextField
                    select
                    {...field}
                    required
                    id="project"
                    label="Project name"
                    type="text"
                    fullWidth
                    error={!!fieldState.error}
                    helperText={fieldState.error?.message}
                  >
                    {projects.map((option) => {
                      return (
                        <MenuItem key={option.metadata.name} value={option.metadata.name}>
                          {getResourceDisplayName(option)}
                        </MenuItem>
                      );
                    })}
                  </TextField>
                )}
              />
            )}
            {sourceProject !== undefined && projectName !== sourceProject && (
              <ProjectChangeInfo sourceProject={sourceProject} />
            )}
            <Controller
              control={ephemeralDashboardForm.control}
              name="dashboardName"
              render={({ field, fieldState }) => (
                <TextField
                  {...field}
                  required
                  margin="dense"
                  id="name"
                  label="Dashboard Name"
                  type="text"
                  fullWidth
                  error={!!fieldState.error}
                  helperText={fieldState.error?.message}
                />
              )}
            />
            <Controller
              control={ephemeralDashboardForm.control}
              name="ttl"
              render={({ field, fieldState }) => (
                <TextField
                  {...field}
                  required
                  margin="dense"
                  id="ttl"
                  label="Time to live (TTL)"
                  type="text"
                  fullWidth
                  error={!!fieldState.error}
                  helperText={fieldState.error?.message ? fieldState.error.message : 'Duration string like 1w, 3d12h..'}
                />
              )}
            />
          </Stack>
        </Dialog.Content>
        <Dialog.Actions>
          <Button variant="contained" disabled={!ephemeralDashboardForm.formState.isValid} type="submit">
            Add
          </Button>
          <Button variant="outlined" color="secondary" onClick={handleClose}>
            Cancel
          </Button>
        </Dialog.Actions>
      </form>
    </FormProvider>
  );
};
